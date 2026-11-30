package verify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

// testKey is a well-formed node public key in key.NodePublic's text form.
func testKey(n int) string {
	return fmt.Sprintf("nodekey:%064x", n)
}

// staticLister returns fixed targets (or an error) and counts calls.
// calls counts list calls, eligibleCalls single-tenant lookups.
type staticLister struct {
	targets       []Target
	err           error
	calls         atomic.Int32
	eligibleCalls atomic.Int32
}

func (l *staticLister) ReadyTenants(context.Context) ([]Target, error) {
	l.calls.Add(1)

	return l.targets, l.err
}

// TenantEligible answers from the same targets: a listed, non-skipped
// tenant is eligible.
func (l *staticLister) TenantEligible(_ context.Context, tenant string) (bool, error) {
	l.eligibleCalls.Add(1)

	if l.err != nil {
		return false, l.err
	}

	for _, t := range l.targets {
		if t.Tenant == tenant {
			return t.Skip == "", nil
		}
	}

	return false, nil
}

// tenant is a fake headscale /verify endpoint.
type tenant struct {
	srv   *httptest.Server
	calls atomic.Int32
}

func (tn *tenant) target(name string) Target {
	return Target{Tenant: name, URL: tn.srv.URL + Path}
}

// newTenant starts a fake tenant whose handler receives the decoded request.
func newTenant(t *testing.T, answer func(w http.ResponseWriter, r *http.Request, req admitRequest)) *tenant {
	t.Helper()

	tn := &tenant{}
	tn.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tn.calls.Add(1)

		var req admitRequest

		body, err := io.ReadAll(r.Body)
		if err == nil {
			err = json.Unmarshal(body, &req)
		}

		if r.Method != http.MethodPost || err != nil || req.NodePublic == "" {
			http.Error(w, "bad request", http.StatusBadRequest)

			return
		}

		answer(w, r, req)
	}))
	t.Cleanup(tn.srv.Close)

	return tn
}

func allowJSON(w http.ResponseWriter, allow bool) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"Allow": allow})
}

func admitting(t *testing.T) *tenant {
	t.Helper()

	return newTenant(t, func(w http.ResponseWriter, _ *http.Request, _ admitRequest) { allowJSON(w, true) })
}

func denying(t *testing.T) *tenant {
	t.Helper()

	return newTenant(t, func(w http.ResponseWriter, _ *http.Request, _ admitRequest) { allowJSON(w, false) })
}

// hanging never answers; cancelled is closed when the caller gives up.
func hanging(t *testing.T) (*tenant, <-chan struct{}) {
	t.Helper()

	cancelled := make(chan struct{})

	var once atomic.Bool

	tn := newTenant(t, func(_ http.ResponseWriter, r *http.Request, _ admitRequest) {
		<-r.Context().Done()

		if once.CompareAndSwap(false, true) {
			close(cancelled)
		}
	})

	return tn, cancelled
}

func failingStatus(t *testing.T, status int) *tenant {
	t.Helper()

	return newTenant(t, func(w http.ResponseWriter, _ *http.Request, _ admitRequest) {
		http.Error(w, "boom", status)
	})
}

// unreachable is a target whose server is already closed (connection refused).
func unreachable(t *testing.T) Target {
	t.Helper()

	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL + Path
	srv.Close()

	return Target{Tenant: "gone", URL: url}
}

// fastConfig keeps timeout tests short. The per-Source limit is generous so
// tests that send many requests without a Source (one shared bucket) are
// not rate limited; the bounds tests set their own.
func fastConfig() Config {
	return Config{
		TenantTimeout:  100 * time.Millisecond,
		Deadline:       300 * time.Millisecond,
		Concurrency:    DefaultConcurrency,
		CacheTTL:       DefaultCacheTTL,
		CacheSize:      DefaultCacheSize,
		GlobalInflight: DefaultGlobalInflight,
		PerSourceRate:  1000,
		PerSourceBurst: 1000,
	}
}

func newTestFanout(t *testing.T, lister TenantLister, cfg Config) (*Fanout, *Metrics) {
	t.Helper()

	m, err := NewMetrics(prometheus.NewRegistry())
	require.NoError(t, err)

	f, err := NewFanout(lister, nil, cfg, m, logr.Discard())
	require.NoError(t, err)

	return f, m
}

func counter(c *prometheus.CounterVec, labels ...string) float64 {
	return testutil.ToFloat64(c.WithLabelValues(labels...))
}
