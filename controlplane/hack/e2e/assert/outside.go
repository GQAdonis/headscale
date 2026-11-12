package main

import (
	"flag"
	"fmt"
	"io"
	"net/netip"
	"strings"
)

// parsePrefixOrAddr reads a prefix ("10.42.0.0/24") or a single address
// ("172.18.0.3", taken as /32 or /128).
func parsePrefixOrAddr(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, fmt.Errorf("parse prefix %q: %w", s, err)
		}

		return p.Masked(), nil
	}

	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("parse address %q: %w", s, err)
	}

	return netip.PrefixFrom(a, a.BitLen()), nil
}

// runOutside (SEC-4, review 6.4 R9/L5):
//
//	outside -cidr 100.64.0.0/10 -prefixes 10.42.0.0/24,10.43.0.0/16,172.18.0.3
//
// holds when no prefix or address overlaps -cidr. headscale's debug gate
// admits the CGNAT range, so a cluster whose pod, Service or node addresses
// fall inside it would expose /debug/* to every pod.
func runOutside(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("outside", flag.ContinueOnError)
	cidr := fs.String("cidr", "", "Prefix nothing may overlap.")
	prefixes := fs.String("prefixes", "", "Comma-separated prefixes or addresses to check.")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}

	outer, err := netip.ParsePrefix(*cidr)
	if err != nil {
		return fmt.Errorf("parse -cidr: %w", err)
	}

	items := splitKeys(*prefixes)
	if len(items) == 0 {
		return fmt.Errorf("give -prefixes")
	}

	overlapping := []string{}

	for _, s := range items {
		p, err := parsePrefixOrAddr(s)
		if err != nil {
			return err
		}

		if p.Overlaps(outer) {
			overlapping = append(overlapping, p.String())
		}
	}

	if len(overlapping) > 0 {
		return fmt.Errorf("%w: %s overlap %s", errViolated, strings.Join(overlapping, ","), outer)
	}

	fmt.Fprintf(stdout, "outside: ok, %d prefixes outside %s\n", len(items), outer)

	return nil
}
