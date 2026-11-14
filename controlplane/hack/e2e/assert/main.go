// Command assert holds the pure assertions of the tenant-isolation e2e
// harness (controlplane/hack/e2e/run.sh, OpenSpec change
// tenant-isolation-acceptance, task 6.2; lifecycle-acceptance, task 6.2).
//
// Each subcommand reads live cluster data (JSON on stdin or from files) and
// exits 0 when the assertion holds, 1 when it is violated and 2 on a usage
// or parse error. The harness runs the same subcommand against a fixture
// for the scenarios whose negative control is fixture-based (SC-4, SC-8,
// SC-9), so the control proves the assertion can fail.
//
//	netmap-clean    SC-4  no forbidden node key in a `tailscale status --json`
//	disjoint        SC-8  tenant prefixes pairwise disjoint (ipam.CheckDisjoint)
//	same-nodes      SC-9  nodes kept their identity across an instance restart
//	monitor-select  SC-10 Services a ServiceMonitor's selector picks
//	prefix          SC-1/SC-2 prefix containment and an unassigned address
//	outside         SEC-4 cluster prefixes and addresses outside a range (CGNAT)
//	freeslot        LC-3  lowest slots neither allocated nor quarantined in the ledger
//
// It prints no credential: its inputs carry node keys and prefixes, which
// are public within the cluster.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// Exit codes shared by every subcommand.
const (
	exitHolds    = 0
	exitViolated = 1
	exitUsage    = 2
)

// maxInput bounds stdin and input files; the largest input (a Service list
// or a tailscale status) is a few hundred KiB.
const maxInput = 8 << 20

// errViolated wraps every assertion failure, so main can tell a violated
// assertion (exit 1) from a usage or parse error (exit 2).
var errViolated = errors.New("assertion violated")

type subcommand func(args []string, stdin io.Reader, stdout io.Writer) error

func subcommands() map[string]subcommand {
	return map[string]subcommand{
		"netmap-clean":   runNetmapClean,
		"disjoint":       runDisjoint,
		"same-nodes":     runSameNodes,
		"monitor-select": runMonitorSelect,
		"prefix":         runPrefix,
		"outside":        runOutside,
		"freeslot":       runFreeSlot,
	}
}

func main() {
	os.Exit(dispatch(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// dispatch reports to stderr best-effort: the exit code carries the
// verdict, and a failed diagnostic write has no one left to tell.
func dispatch(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "usage: assert <netmap-clean|disjoint|same-nodes|monitor-select|prefix|outside|freeslot> [flags]")

		return exitUsage
	}

	cmd, ok := subcommands()[args[0]]
	if !ok {
		_, _ = fmt.Fprintf(stderr, "assert: unknown subcommand %q\n", args[0])

		return exitUsage
	}

	err := cmd(args[1:], stdin, stdout)

	switch {
	case err == nil:
		return exitHolds
	case errors.Is(err, errViolated):
		_, _ = fmt.Fprintf(stderr, "assert %s: %v\n", args[0], err)

		return exitViolated
	default:
		_, _ = fmt.Fprintf(stderr, "assert %s: %v\n", args[0], err)

		return exitUsage
	}
}

// readAllBounded reads r up to maxInput bytes and refuses anything larger,
// so a truncated document is never parsed as if it were complete.
func readAllBounded(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxInput+1))
	if err != nil {
		return nil, fmt.Errorf("read input: %w", err)
	}

	if len(b) > maxInput {
		return nil, fmt.Errorf("input exceeds %d bytes", maxInput)
	}

	return b, nil
}

func readFileBounded(path string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the path is a harness argument.
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }() // read-only: a close error cannot lose data.

	return readAllBounded(f)
}

// writeResult writes a subcommand's result line; a failed write fails the
// subcommand, since the harness parses stdout.
func writeResult(w io.Writer, format string, args ...any) error {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		return fmt.Errorf("write result: %w", err)
	}

	return nil
}
