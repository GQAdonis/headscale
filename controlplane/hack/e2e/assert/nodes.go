package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"slices"

	clientv1 "github.com/juanfont/headscale/gen/client/v1"
)

// nodesByName indexes a node list by headscale name, keeping every node
// that carries the name (a re-registration can create a second one).
func nodesByName(list clientv1.ListNodesOutputBody) map[string][]clientv1.Node {
	out := make(map[string][]clientv1.Node, len(list.Nodes))
	for _, n := range list.Nodes {
		out[n.Name] = append(out[n.Name], n)
	}

	return out
}

func sortedCopy(s []string) []string {
	c := slices.Clone(s)
	slices.Sort(c)

	return c
}

// checkSameNodes fails unless each named node exists exactly once before
// and after, with the same ID, machine key, node key and IP addresses, and
// is online after. A restart that lost the noise key or the database forces
// the client to register again, which changes the ID or the IPs or leaves
// the old node offline.
func checkSameNodes(before, after clientv1.ListNodesOutputBody, names []string) error {
	if len(names) == 0 {
		return fmt.Errorf("%w: no node names given; the check would be vacuous", errViolated)
	}

	b, a := nodesByName(before), nodesByName(after)

	for _, name := range names {
		if len(b[name]) != 1 {
			return fmt.Errorf("%w: node %s appears %d times before the restart", errViolated, name, len(b[name]))
		}

		if len(a[name]) != 1 {
			return fmt.Errorf("%w: node %s appears %d times after the restart (re-registration)", errViolated, name, len(a[name]))
		}

		nb, na := b[name][0], a[name][0]

		switch {
		case nb.Id != na.Id:
			return fmt.Errorf("%w: node %s changed id %s -> %s", errViolated, name, nb.Id, na.Id)
		case nb.MachineKey != na.MachineKey:
			return fmt.Errorf("%w: node %s changed machine key", errViolated, name)
		case nb.NodeKey != na.NodeKey:
			return fmt.Errorf("%w: node %s changed node key (re-auth)", errViolated, name)
		case !slices.Equal(sortedCopy(nb.IpAddresses), sortedCopy(na.IpAddresses)):
			return fmt.Errorf("%w: node %s changed addresses %v -> %v", errViolated, name, nb.IpAddresses, na.IpAddresses)
		case !na.Online:
			return fmt.Errorf("%w: node %s is not online after the restart", errViolated, name)
		}
	}

	return nil
}

func readNodeList(path string) (clientv1.ListNodesOutputBody, error) {
	var list clientv1.ListNodesOutputBody

	raw, err := readFileBounded(path)
	if err != nil {
		return list, err
	}

	if err := json.Unmarshal(raw, &list); err != nil {
		return list, fmt.Errorf("parse node list %s: %w", path, err)
	}

	return list, nil
}

// runSameNodes compares two GET /api/v1/node bodies.
func runSameNodes(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("same-nodes", flag.ContinueOnError)
	beforePath := fs.String("before", "", "GET /api/v1/node body before the restart.")
	afterPath := fs.String("after", "", "GET /api/v1/node body after the restart.")
	names := fs.String("names", "", "Comma-separated node names that must keep their identity.")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}

	if *beforePath == "" || *afterPath == "" {
		return fmt.Errorf("-before and -after are required")
	}

	before, err := readNodeList(*beforePath)
	if err != nil {
		return err
	}

	after, err := readNodeList(*afterPath)
	if err != nil {
		return err
	}

	if err := checkSameNodes(before, after, splitKeys(*names)); err != nil {
		return err
	}

	fmt.Fprintf(stdout, "same-nodes: ok, %s kept id, keys and addresses and are online\n", *names)

	return nil
}
