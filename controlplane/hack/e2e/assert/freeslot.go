package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strings"

	"github.com/juanfont/headscale/controlplane/internal/ipam"
)

// quarantineKeyPrefix starts every quarantine record key of the address
// ledger (quarantine.<tenant>.<n>, internal/ipam/ledger.go).
const quarantineKeyPrefix = "quarantine."

// ledgerConfigMap is the part of `kubectl get configmap
// tenant-address-ledger -o json` the LC-3 assertion reads.
type ledgerConfigMap struct {
	Data map[string]string `json:"data"`
}

// freeSlots is the LC-3 record: the lowest IPv4 and IPv6 slot of the
// default pool that is neither reserved, allocated nor quarantined.
type freeSlots struct {
	IPv4              string `json:"ipv4"`
	IPv4Index         int    `json:"ipv4Index"`
	IPv6              string `json:"ipv6"`
	IPv6Index         int    `json:"ipv6Index"`
	Allocations       int    `json:"allocations"`
	QuarantineRecords int    `json:"quarantineRecords"`
}

// ledgerUsed returns every prefix the ledger holds: live allocations and
// the prefixes of every quarantine record. A record counts whatever its
// releasedAt, which is exact while the run's quarantine (720h) exceeds the
// age of every record. Any entry that does not decode is a parse error.
func ledgerUsed(data map[string]string) (used []netip.Prefix, allocs, records int, err error) {
	used = []netip.Prefix{}

	for key, raw := range data {
		if strings.HasPrefix(key, quarantineKeyPrefix) {
			var r ipam.QuarantineRecord
			if err := json.Unmarshal([]byte(raw), &r); err != nil {
				return nil, 0, 0, fmt.Errorf("quarantine record %q: %w", key, err)
			}

			if !r.IPv4.IsValid() || !r.IPv6.IsValid() {
				return nil, 0, 0, fmt.Errorf("quarantine record %q lacks a prefix", key)
			}

			used = append(used, r.IPv4, r.IPv6)
			records++

			continue
		}

		var a ipam.Allocation
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			return nil, 0, 0, fmt.Errorf("ledger entry %q: %w", key, err)
		}

		if !a.IPv4.IsValid() || !a.IPv6.IsValid() {
			return nil, 0, 0, fmt.Errorf("ledger entry %q lacks a prefix", key)
		}

		used = append(used, a.IPv4, a.IPv6)
		allocs++
	}

	return used, allocs, records, nil
}

// lowestFree returns the index of the lowest slot of f overlapping no used
// prefix: the slot the allocator picks for a new tenant (ipam pick).
func lowestFree(f ipam.Family, used []netip.Prefix) (int, error) {
	for i := range f.Slots() {
		if !slices.ContainsFunc(used, f.Slot(i).Overlaps) {
			return i, nil
		}
	}

	return 0, fmt.Errorf("%w: no free /%d in %s", errViolated, f.SlotBits, f.Prefix)
}

// slotIndex returns the index of p when p is exactly one slot of f.
func slotIndex(f ipam.Family, p netip.Prefix) (int, bool) {
	for i := range f.Slots() {
		if f.Slot(i) == p {
			return i, true
		}
	}

	return 0, false
}

// checkBelow requires prefix (when given) to be one slot of f with an
// index lower than free.
func checkBelow(f ipam.Family, prefix string, free int) error {
	if prefix == "" {
		return nil
	}

	p, err := netip.ParsePrefix(prefix)
	if err != nil {
		return fmt.Errorf("parse %q: %w", prefix, err)
	}

	i, ok := slotIndex(f, p)

	switch {
	case !ok:
		return fmt.Errorf("%w: %s is not a /%d slot of %s", errViolated, p, f.SlotBits, f.Prefix)
	case i >= free:
		return fmt.Errorf("%w: %s is slot %d, not below the lowest free slot %d (%s)",
			errViolated, p, i, free, f.Slot(free))
	}

	return nil
}

// runFreeSlot (LC-3): stdin is the address ledger ConfigMap. It prints, as
// JSON, the lowest IPv4 and IPv6 slots of the default pool that are
// neither reserved, allocated nor quarantined. -below-ipv4 and -below-ipv6
// name prefixes (gamma's quarantined /22 and /64) that must be slots below
// those, so that ignoring quarantine would hand them out first.
func runFreeSlot(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("freeslot", flag.ContinueOnError)
	belowV4 := fs.String("below-ipv4", "", "An IPv4 slot that must lie below the lowest free one.")
	belowV6 := fs.String("below-ipv6", "", "An IPv6 slot that must lie below the lowest free one.")

	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}

	in, err := readAllBounded(stdin)
	if err != nil {
		return err
	}

	var cm ledgerConfigMap
	if err := json.Unmarshal(in, &cm); err != nil {
		return fmt.Errorf("parse ledger ConfigMap: %w", err)
	}

	used, allocs, records, err := ledgerUsed(cm.Data)
	if err != nil {
		return err
	}

	pool := ipam.DefaultPool()
	used = append(used, pool.Reserved...)

	v4, err := lowestFree(pool.IPv4, used)
	if err != nil {
		return err
	}

	v6, err := lowestFree(pool.IPv6, used)
	if err != nil {
		return err
	}

	out := freeSlots{
		IPv4:              pool.IPv4.Slot(v4).String(),
		IPv4Index:         v4,
		IPv6:              pool.IPv6.Slot(v6).String(),
		IPv6Index:         v6,
		Allocations:       allocs,
		QuarantineRecords: records,
	}

	if err := json.NewEncoder(stdout).Encode(out); err != nil {
		return fmt.Errorf("encode result: %w", err)
	}

	if err := checkBelow(pool.IPv4, *belowV4, v4); err != nil {
		return err
	}

	return checkBelow(pool.IPv6, *belowV6, v6)
}
