// Command derpflood opens many concurrent DERP connections, each with a
// fresh node key that no tenant registered, against the shared derper. The
// derper asks the operator's /verify fan-out about every one of them, so
// the flood exercises the global inflight bound and the per-source rate
// limit (scenario SEC-6, security review 6.4 R14/H2).
//
// It prints one JSON summary line on stdout and exits 0 when it ran to the
// end; the harness judges the operator, not this program's counts.
//
// With -key-file it is the registered-key relay probe of the lifecycle
// scenarios LC-1 and LC-4 (OpenSpec change lifecycle-acceptance): every
// connection uses the node private key read from that file (the key of a
// client registered in a tenant, "privkey:<64 hex>"), one per wave, with
// -wave-gap between waves, and the summary names the matching public node
// key so the harness can check which key was probed. The private key is
// never printed. Upstream derpprobe always generates fresh keys, so it
// cannot probe a registered one.
//
// This directory is its own Go module (go.mod without requirements): the
// image build resolves tailscale.com at the version of the repository root
// go.mod, and the controlplane module's ./... never compiles it.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"tailscale.com/derp"
	"tailscale.com/derp/derphttp"
	"tailscale.com/net/netmon"
	"tailscale.com/types/key"
)

type summary struct {
	URL         string `json:"url"`
	Waves       int    `json:"waves"`
	PerWave     int    `json:"perWave"`
	Attempted   int64  `json:"attempted"`
	Admitted    int64  `json:"admitted"`
	Refused     int64  `json:"refused"`
	ConnectErrs int64  `json:"connectErrors"`
	DurationSec int64  `json:"durationSec"`
	// FirstConnectError is the first connect failure, so a run where no
	// connection reached the derper is diagnosable. It names the URL and
	// the dial or TLS failure; node keys are fresh and never registered.
	FirstConnectError string `json:"firstConnectError,omitempty"`
	// NodeKey is the public node key probed with -key-file ("" otherwise).
	NodeKey string `json:"nodeKey,omitempty"`
}

type counters struct {
	attempted, admitted, refused, connectErrs atomic.Int64

	firstErrOnce sync.Once
	firstErr     string
}

func (c *counters) connectFailed(err error) {
	c.connectErrs.Add(1)
	c.firstErrOnce.Do(func() { c.firstErr = err.Error() })
}

func main() {
	url := flag.String("url", "https://derp.know-me.tools/derp", "DERP server URL.")
	n := flag.Int("n", 300, "Concurrent connections per wave.")
	waves := flag.Int("waves", 3, "Number of waves.")
	hold := flag.Duration("hold", 10*time.Second, "How long an admitted connection is held open.")
	timeout := flag.Duration("timeout", 20*time.Second, "Per-connection deadline for connect and the first message.")
	minDuration := flag.Duration("min-duration", 0,
		"Keep starting waves (at least -waves of them) until this much time has passed. "+
			"A derper refuses unregistered keys within milliseconds, so without it the flood is over before anything can join during it.")
	waveGap := flag.Duration("wave-gap", time.Second,
		"Pause between waves started only to fill -min-duration; with -key-file, the pause between every two waves.")
	keyFile := flag.String("key-file", "",
		"File holding a node private key (privkey:<64 hex>) used for every connection instead of fresh keys.")
	flag.Parse()

	if *n < 1 || *waves < 1 {
		log.Fatalf("derpflood: -n and -waves must be >= 1")
	}

	newKey := key.NewNode
	nodeKey := ""

	if *keyFile != "" {
		priv, err := loadNodeKey(*keyFile)
		if err != nil {
			log.Fatalf("derpflood: %v", err)
		}

		newKey = func() key.NodePrivate { return priv }
		nodeKey = priv.Public().String()
	}

	netMon := netmon.NewStatic()
	quiet := func(string, ...any) {}
	start := time.Now()

	var c counters

	ran := 0
	for ran < *waves || time.Since(start) < *minDuration {
		if ran >= *waves || (*keyFile != "" && ran > 0) {
			time.Sleep(*waveGap)
		}
		ran++

		var wg sync.WaitGroup

		for range *n {
			wg.Add(1)

			go func() {
				defer wg.Done()
				one(newKey(), *url, *timeout, *hold, netMon, quiet, &c)
			}()
		}

		wg.Wait()
	}

	out := summary{
		URL:         *url,
		Waves:       ran,
		PerWave:     *n,
		Attempted:   c.attempted.Load(),
		Admitted:    c.admitted.Load(),
		Refused:     c.refused.Load(),
		ConnectErrs: c.connectErrs.Load(),
		DurationSec: int64(time.Since(start).Seconds()),

		FirstConnectError: c.firstErr,
		NodeKey:           nodeKey,
	}

	if err := json.NewEncoder(os.Stdout).Encode(out); err != nil {
		fmt.Fprintf(os.Stderr, "derpflood: encode summary: %v\n", err)
		os.Exit(1)
	}
}

// loadNodeKey reads a node private key in its text form (privkey:<hex>).
func loadNodeKey(path string) (key.NodePrivate, error) {
	b, err := os.ReadFile(path) //nolint:gosec // G304: the path is a flag of this test tool.
	if err != nil {
		return key.NodePrivate{}, fmt.Errorf("read -key-file: %w", err)
	}

	var priv key.NodePrivate
	if err := priv.UnmarshalText(bytes.TrimSpace(b)); err != nil {
		return key.NodePrivate{}, fmt.Errorf("parse -key-file: %w", err)
	}

	return priv, nil
}

// one connects with node key priv (fresh, or the -key-file key) and waits
// for the server's first message: ServerInfo means admitted; an error
// after the connect means the derper closed the connection (refused by
// /verify, rate limited or overloaded, all of which deny).
func one(priv key.NodePrivate, url string, timeout, hold time.Duration, netMon *netmon.Monitor, logf func(string, ...any), c *counters) {
	c.attempted.Add(1)

	dc, err := derphttp.NewClient(priv, url, logf, netMon)
	if err != nil {
		c.connectFailed(err)

		return
	}
	defer dc.Close()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := dc.Connect(ctx); err != nil {
		c.connectFailed(err)

		return
	}

	first := make(chan error, 1)

	go func() {
		m, err := dc.Recv()
		if err != nil {
			first <- err

			return
		}

		if _, ok := m.(derp.ServerInfoMessage); !ok {
			first <- fmt.Errorf("unexpected first message %T", m)

			return
		}

		first <- nil
	}()

	select {
	case err := <-first:
		if err != nil {
			c.refused.Add(1)

			return
		}
	case <-ctx.Done():
		c.refused.Add(1)

		return
	}

	c.admitted.Add(1)
	time.Sleep(hold)
}
