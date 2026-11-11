package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
)

// nodeKeyPrefix is the text form prefix of a Tailscale node public key, as
// printed by `tailscale status --json` and by headscale's /api/v1/node.
const nodeKeyPrefix = "nodekey:"

// tailscaleStatus is the part of `tailscale status --json` (ipnstate.Status)
// the netmap assertion reads. Peer is keyed by node public key.
type tailscaleStatus struct {
	BackendState string                `json:"BackendState"`
	Self         *peerStatus           `json:"Self"`
	Peer         map[string]peerStatus `json:"Peer"`
}

type peerStatus struct {
	PublicKey    string   `json:"PublicKey"`
	HostName     string   `json:"HostName"`
	TailscaleIPs []string `json:"TailscaleIPs"`
}

// normalizeNodeKey returns key in "nodekey:<hex>" form, lower case.
func normalizeNodeKey(key string) string {
	k := strings.ToLower(strings.TrimSpace(key))
	if k == "" || strings.HasPrefix(k, nodeKeyPrefix) {
		return k
	}

	return nodeKeyPrefix + k
}

// netmapKeys returns every node key a status mentions: Self, the Peer map
// keys and each peer's PublicKey.
func netmapKeys(st tailscaleStatus) []string {
	keys := []string{}

	if st.Self != nil && st.Self.PublicKey != "" {
		keys = append(keys, normalizeNodeKey(st.Self.PublicKey))
	}

	for k, p := range st.Peer {
		keys = append(keys, normalizeNodeKey(k))
		if p.PublicKey != "" {
			keys = append(keys, normalizeNodeKey(p.PublicKey))
		}
	}

	slices.Sort(keys)

	return slices.Compact(keys)
}

// checkNetmapClean fails when any forbidden key appears in st, when the
// forbidden set is empty (the check would be vacuous), or when a required
// peer is missing (the netmap is not populated, so absence proves nothing).
func checkNetmapClean(st tailscaleStatus, forbidden, required []string) error {
	if len(forbidden) == 0 {
		return fmt.Errorf("%w: no forbidden keys given; the check would be vacuous", errViolated)
	}

	present := netmapKeys(st)

	for _, req := range required {
		if !slices.Contains(present, normalizeNodeKey(req)) {
			return fmt.Errorf("%w: required peer %s is not in the netmap", errViolated, normalizeNodeKey(req))
		}
	}

	for _, f := range forbidden {
		if slices.Contains(present, normalizeNodeKey(f)) {
			return fmt.Errorf("%w: netmap contains forbidden node key %s", errViolated, normalizeNodeKey(f))
		}
	}

	return nil
}

// splitKeys parses newline- or comma-separated keys, ignoring blanks.
func splitKeys(s string) []string {
	out := []string{}

	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == ',' || r == ' ' }) {
		if f != "" {
			out = append(out, f)
		}
	}

	return out
}

// runNetmapClean: stdin is `tailscale status --json`.
//
//	-forbidden-file  file with the other tenant's node keys, one per line
//	-require         comma-separated keys that must be present (same tenant)
func runNetmapClean(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("netmap-clean", flag.ContinueOnError)
	forbiddenFile := fs.String("forbidden-file", "", "File of forbidden node keys, one per line.")
	require := fs.String("require", "", "Comma-separated node keys that must be in the netmap.")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}

	if *forbiddenFile == "" {
		return fmt.Errorf("-forbidden-file is required")
	}

	raw, err := readFileBounded(*forbiddenFile)
	if err != nil {
		return err
	}

	in, err := readAllBounded(stdin)
	if err != nil {
		return err
	}

	var st tailscaleStatus
	if err := json.Unmarshal(in, &st); err != nil {
		return fmt.Errorf("parse tailscale status: %w", err)
	}

	if err := checkNetmapClean(st, splitKeys(string(raw)), splitKeys(*require)); err != nil {
		return err
	}

	fmt.Fprintf(stdout, "netmap-clean: ok, %d keys in netmap, none of %d forbidden\n",
		len(netmapKeys(st)), len(splitKeys(string(raw))))

	return nil
}
