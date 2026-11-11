package main

import (
	"flag"
	"fmt"
	"io"
	"net/netip"
	"slices"
)

// lastUnassigned returns the highest address of p (excluding the broadcast
// address of an IPv4 prefix) that is not in used. SC-2's negative control
// pings it: inside the tenant's prefix, assigned to no node.
func lastUnassigned(p netip.Prefix, used []netip.Addr) (netip.Addr, error) {
	p = p.Masked()

	// Last address of the prefix: set every host bit.
	b := p.Addr().AsSlice()
	for i := p.Bits(); i < len(b)*8; i++ {
		b[i/8] |= 1 << (7 - i%8)
	}

	last, _ := netip.AddrFromSlice(b)
	if last.Is4() {
		last = last.Prev() // skip the broadcast address
	}

	for a := last; a.IsValid() && p.Contains(a) && a != p.Addr(); a = a.Prev() {
		if !slices.Contains(used, a) {
			return a, nil
		}
	}

	return netip.Addr{}, fmt.Errorf("%w: no unassigned address in %s", errViolated, p)
}

// runPrefix:
//
//	prefix -outer 100.64.0.0/10 -inner 100.64.4.0/22   inner within outer
//	prefix -unassigned 100.64.4.0/22 -used ip,ip       print a free address
func runPrefix(args []string, _ io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("prefix", flag.ContinueOnError)
	outer := fs.String("outer", "", "Enclosing prefix.")
	inner := fs.String("inner", "", "Prefix that must lie within -outer.")
	unassigned := fs.String("unassigned", "", "Prefix to pick an unassigned address from.")
	used := fs.String("used", "", "Comma-separated assigned addresses.")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}

	switch {
	case *outer != "" && *inner != "":
		o, err := netip.ParsePrefix(*outer)
		if err != nil {
			return fmt.Errorf("parse -outer: %w", err)
		}

		i, err := netip.ParsePrefix(*inner)
		if err != nil {
			return fmt.Errorf("%w: -inner %q is not a prefix", errViolated, *inner)
		}

		if i.Bits() < o.Bits() || !o.Contains(i.Addr()) {
			return fmt.Errorf("%w: %s is not within %s", errViolated, i, o)
		}

		fmt.Fprintf(stdout, "prefix: ok, %s within %s\n", i, o)

		return nil
	case *unassigned != "":
		p, err := netip.ParsePrefix(*unassigned)
		if err != nil {
			return fmt.Errorf("parse -unassigned: %w", err)
		}

		var addrs []netip.Addr

		for _, s := range splitKeys(*used) {
			a, err := netip.ParseAddr(s)
			if err != nil {
				return fmt.Errorf("parse -used %q: %w", s, err)
			}

			addrs = append(addrs, a)
		}

		a, err := lastUnassigned(p, addrs)
		if err != nil {
			return err
		}

		fmt.Fprintln(stdout, a)

		return nil
	default:
		return fmt.Errorf("give -outer and -inner, or -unassigned")
	}
}
