package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	bravoC1Key = "nodekey:b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1"
	alphaC2Key = "nodekey:a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2a2"
)

func run(t *testing.T, stdinFile string, args ...string) (int, string, string) {
	t.Helper()

	var stdin bytes.Buffer

	if stdinFile != "" {
		b, err := os.ReadFile(filepath.Join("testdata", stdinFile))
		require.NoError(t, err)
		stdin.Write(b)
	}

	var stdout, stderr bytes.Buffer
	code := dispatch(args, &stdin, &stdout, &stderr)

	return code, stdout.String(), stderr.String()
}

func writeTemp(t *testing.T, content string) string {
	t.Helper()

	p := filepath.Join(t.TempDir(), "f")
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))

	return p
}

func TestDispatchUsage(t *testing.T) {
	code, _, _ := run(t, "")
	require.Equal(t, exitUsage, code)

	code, _, stderr := run(t, "", "nope")
	require.Equal(t, exitUsage, code)
	require.Contains(t, stderr, "unknown subcommand")
}

func TestNetmapClean(t *testing.T) {
	forbidden := writeTemp(t, bravoC1Key+"\nnodekey:b2b2\n")

	tests := []struct {
		name     string
		fixture  string
		require  string
		expected int
	}{
		{name: "clean netmap holds", fixture: "sc4-status-clean.json", require: alphaC2Key, expected: exitHolds},
		{name: "fixture with bravo key is caught", fixture: "sc4-status-with-bravo.json", require: alphaC2Key, expected: exitViolated},
		{name: "missing same-tenant peer is vacuous", fixture: "sc4-status-clean.json", require: "nodekey:ffff", expected: exitViolated},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, _ := run(t, tt.fixture, "netmap-clean", "-forbidden-file", forbidden, "-require", tt.require)
			require.Equal(t, tt.expected, code)
		})
	}
}

func TestNetmapCleanRefusesEmptyForbiddenSet(t *testing.T) {
	code, _, stderr := run(t, "sc4-status-clean.json", "netmap-clean", "-forbidden-file", writeTemp(t, "\n"))
	require.Equal(t, exitViolated, code)
	require.Contains(t, stderr, "vacuous")
}

func TestNormalizeNodeKey(t *testing.T) {
	require.Equal(t, "nodekey:abcd", normalizeNodeKey("ABCD"))
	require.Equal(t, "nodekey:abcd", normalizeNodeKey(" nodekey:abcd "))
	require.Empty(t, normalizeNodeKey(""))
}

func TestDisjoint(t *testing.T) {
	code, _, _ := run(t, "sc8-tenants-disjoint.json", "disjoint", "-require", "alpha,bravo,sc8-1")
	require.Equal(t, exitHolds, code)

	code, _, stderr := run(t, "sc8-tenants-overlap.json", "disjoint")
	require.Equal(t, exitViolated, code)
	require.Contains(t, stderr, "overlap")

	code, _, _ = run(t, "sc8-tenants-disjoint.json", "disjoint", "-require", "sc8-9")
	require.Equal(t, exitViolated, code)
}

func TestDisjointRejectsPrefixOutsidePool(t *testing.T) {
	in := `{"items":[{"metadata":{"name":"a"},"status":{"ipv4Prefix":"10.0.0.0/22","ipv6Prefix":"fd7a:115c:a1e0:1::/64"}},` +
		`{"metadata":{"name":"b"},"status":{"ipv4Prefix":"100.64.8.0/22","ipv6Prefix":"fd7a:115c:a1e0:2::/64"}}]}`

	var stdout, stderr bytes.Buffer
	code := dispatch([]string{"disjoint"}, strings.NewReader(in), &stdout, &stderr)
	require.Equal(t, exitViolated, code)
	require.Contains(t, stderr.String(), "outside")
}

func TestSameNodes(t *testing.T) {
	before := filepath.Join("testdata", "sc9-nodes-before.json")

	tests := []struct {
		name     string
		after    string
		expected int
	}{
		{name: "restart with pvc keeps identity", after: "sc9-nodes-after-restart.json", expected: exitHolds},
		{name: "restart without pvc forces re-registration", after: "sc9-nodes-after-no-pvc.json", expected: exitViolated},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, _ := run(t, "", "same-nodes", "-before", before,
				"-after", filepath.Join("testdata", tt.after), "-names", "alpha-c1,alpha-c2")
			require.Equal(t, tt.expected, code)
		})
	}
}

func TestSameNodesRefusesEmptyNames(t *testing.T) {
	before := filepath.Join("testdata", "sc9-nodes-before.json")
	code, _, _ := run(t, "", "same-nodes", "-before", before, "-after", before, "-names", "")
	require.Equal(t, exitViolated, code)
}

func TestMonitorSelect(t *testing.T) {
	sm := filepath.Join("..", "..", "..", "..", "deploy", "components", "monitoring", "servicemonitor.yaml")

	code, stdout, stderr := run(t, "services.json", "monitor-select", "-servicemonitor", sm,
		"-expect", "tenant-alpha/headscale,tenant-bravo/headscale", "-reject", "e2e-harness/headscale-decoy")
	require.Equal(t, exitHolds, code, stderr)
	require.NotContains(t, stdout, "headscale-decoy")

	code, _, _ = run(t, "services.json", "monitor-select", "-servicemonitor", sm, "-expect", "e2e-harness/headscale-decoy")
	require.Equal(t, exitViolated, code)
}

func TestPrefix(t *testing.T) {
	code, _, _ := run(t, "", "prefix", "-outer", "100.64.0.0/10", "-inner", "100.64.4.0/22")
	require.Equal(t, exitHolds, code)

	code, _, _ = run(t, "", "prefix", "-outer", "100.64.0.0/10", "-inner", "10.0.0.0/22")
	require.Equal(t, exitViolated, code)

	code, stdout, _ := run(t, "", "prefix", "-unassigned", "100.64.4.0/22", "-used", "100.64.4.1,100.64.7.254")
	require.Equal(t, exitHolds, code)
	require.Equal(t, "100.64.7.253\n", stdout)
}

func TestOutside(t *testing.T) {
	tests := []struct {
		name     string
		prefixes string
		expected int
	}{
		{name: "k3s defaults are outside cgnat", prefixes: "10.42.0.0/24,10.42.1.0/24,10.43.0.0/16,172.18.0.2,172.18.0.3", expected: exitHolds},
		{name: "pod range inside cgnat", prefixes: "10.42.0.0/24,100.64.0.0/16", expected: exitViolated},
		{name: "node address inside cgnat", prefixes: "172.18.0.2,100.100.1.7", expected: exitViolated},
		{name: "range enclosing cgnat", prefixes: "100.0.0.0/8", expected: exitViolated},
		{name: "ipv6 node address", prefixes: "fd00::1", expected: exitHolds},
		{name: "unparsable entry", prefixes: "10.42.0.0/24,nope", expected: exitUsage},
		{name: "empty list", prefixes: "", expected: exitUsage},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, _ := run(t, "", "outside", "-cidr", "100.64.0.0/10", "-prefixes", tt.prefixes)
			require.Equal(t, tt.expected, code)
		})
	}
}

// LC-3: gamma's quarantined slot 2 is skipped, so the lowest free slot is
// 3 in both families (slot 4 is held by sc8-1 in this fixture), and gamma's
// slots lie below it.
func TestFreeSlot(t *testing.T) {
	tests := []struct {
		name     string
		fixture  string
		args     []string
		expected int
		output   string
	}{
		{
			name:     "lowest free skips quarantine",
			fixture:  "lc3-ledger.json",
			expected: exitHolds,
			output:   `"ipv4":"100.64.12.0/22","ipv4Index":3,"ipv6":"fd7a:115c:a1e0:3::/64","ipv6Index":3`,
		},
		{
			name:     "gamma below the free slots",
			fixture:  "lc3-ledger.json",
			args:     []string{"-below-ipv4", "100.64.8.0/22", "-below-ipv6", "fd7a:115c:a1e0:2::/64"},
			expected: exitHolds,
		},
		{
			name:     "a slot above the free one is violated",
			fixture:  "lc3-ledger.json",
			args:     []string{"-below-ipv4", "100.64.16.0/22"},
			expected: exitViolated,
		},
		{
			name:     "not a slot is violated",
			fixture:  "lc3-ledger.json",
			args:     []string{"-below-ipv6", "fd7a:115c:a1e0:2::/56"},
			expected: exitViolated,
		},
		{
			name:     "malformed quarantine record is a parse error",
			fixture:  "lc3-ledger-malformed.json",
			expected: exitUsage,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, tt.fixture, append([]string{"freeslot"}, tt.args...)...)
			require.Equal(t, tt.expected, code, "stderr: %s", stderr)
			require.Contains(t, stdout, tt.output)
		})
	}
}

// Without any ledger entry the lowest free slots are the first ones.
func TestFreeSlotEmptyLedger(t *testing.T) {
	var stdout, stderr bytes.Buffer

	code := dispatch([]string{"freeslot"}, strings.NewReader(`{"data":{}}`), &stdout, &stderr)
	require.Equal(t, exitHolds, code, stderr.String())
	require.Contains(t, stdout.String(), `"ipv4":"100.64.0.0/22","ipv4Index":0`)
}
