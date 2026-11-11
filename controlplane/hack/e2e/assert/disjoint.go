package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"slices"

	"github.com/juanfont/headscale/controlplane/internal/ipam"
)

// tenantList is the part of `kubectl get tenants -o json` the SC-8
// assertion reads.
type tenantList struct {
	Items []struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		Status struct {
			IPv4Prefix string `json:"ipv4Prefix"`
			IPv6Prefix string `json:"ipv6Prefix"`
		} `json:"status"`
	} `json:"items"`
}

// allocationsFromTenants parses every tenant's status prefixes. A tenant
// without both prefixes is skipped unless it is required.
func allocationsFromTenants(tl tenantList, required []string) (map[string]ipam.Allocation, error) {
	allocs := make(map[string]ipam.Allocation, len(tl.Items))
	pool := ipam.DefaultPool()

	for _, t := range tl.Items {
		name := t.Metadata.Name
		if t.Status.IPv4Prefix == "" && t.Status.IPv6Prefix == "" && !slices.Contains(required, name) {
			continue
		}

		v4, err4 := netip.ParsePrefix(t.Status.IPv4Prefix)
		v6, err6 := netip.ParsePrefix(t.Status.IPv6Prefix)

		if err4 != nil || err6 != nil {
			return nil, fmt.Errorf("%w: tenant %s has no valid ipv4Prefix/ipv6Prefix (%q, %q)",
				errViolated, name, t.Status.IPv4Prefix, t.Status.IPv6Prefix)
		}

		if !pool.IPv4.Prefix.Contains(v4.Addr()) || v4.Bits() < pool.IPv4.Prefix.Bits() {
			return nil, fmt.Errorf("%w: tenant %s ipv4Prefix %s is outside %s", errViolated, name, v4, pool.IPv4.Prefix)
		}

		if !pool.IPv6.Prefix.Contains(v6.Addr()) || v6.Bits() < pool.IPv6.Prefix.Bits() {
			return nil, fmt.Errorf("%w: tenant %s ipv6Prefix %s is outside %s", errViolated, name, v6, pool.IPv6.Prefix)
		}

		allocs[name] = ipam.Allocation{IPv4: v4, IPv6: v6}
	}

	for _, r := range required {
		if _, ok := allocs[r]; !ok {
			return nil, fmt.Errorf("%w: required tenant %s is missing", errViolated, r)
		}
	}

	return allocs, nil
}

// runDisjoint: stdin is a TenantList. -require lists tenants that must be
// present with both prefixes. Every allocated tenant must be pairwise
// disjoint from every other (ipam.CheckDisjoint, the allocator's own
// oracle).
func runDisjoint(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("disjoint", flag.ContinueOnError)
	require := fs.String("require", "", "Comma-separated tenant names that must hold both prefixes.")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}

	in, err := readAllBounded(stdin)
	if err != nil {
		return err
	}

	var tl tenantList
	if err := json.Unmarshal(in, &tl); err != nil {
		return fmt.Errorf("parse tenant list: %w", err)
	}

	allocs, err := allocationsFromTenants(tl, splitKeys(*require))
	if err != nil {
		return err
	}

	if len(allocs) < 2 { //nolint:mnd // disjointness needs at least a pair.
		return fmt.Errorf("%w: %d allocated tenants; disjointness needs at least two", errViolated, len(allocs))
	}

	if err := ipam.CheckDisjoint(allocs); err != nil {
		return fmt.Errorf("%w: %w", errViolated, err)
	}

	fmt.Fprintf(stdout, "disjoint: ok, %d tenants pairwise disjoint\n", len(allocs))

	return nil
}
