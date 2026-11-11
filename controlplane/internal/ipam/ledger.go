package ipam

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sort"

	corev1 "k8s.io/api/core/v1"
)

// AnnotationPool records the pool fingerprint on the ledger ConfigMap.
const AnnotationPool = "tenancy.know-me.tools/address-pool"

// ErrLedgerCorrupt is returned when a ledger entry cannot be decoded. Manual
// edits to the ledger are unsupported.
var ErrLedgerCorrupt = errors.New("address ledger is corrupt")

// Allocation is the pair of prefixes held by one tenant.
type Allocation struct {
	IPv4 netip.Prefix `json:"ipv4"`
	IPv6 netip.Prefix `json:"ipv6"`
}

// IsZero reports whether neither prefix is set.
func (a Allocation) IsZero() bool {
	return !a.IPv4.IsValid() && !a.IPv6.IsValid()
}

func (a Allocation) prefixes() []netip.Prefix {
	var out []netip.Prefix
	if a.IPv4.IsValid() {
		out = append(out, a.IPv4)
	}

	if a.IPv6.IsValid() {
		out = append(out, a.IPv6)
	}

	return out
}

// decodeLedger reads every tenant entry from the ledger ConfigMap. Keys are
// tenant names; values are JSON-encoded Allocations.
func decodeLedger(cm *corev1.ConfigMap) (map[string]Allocation, error) {
	entries := make(map[string]Allocation, len(cm.Data))

	for tenant, raw := range cm.Data {
		var a Allocation
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			return nil, fmt.Errorf("%w: entry %q: %w", ErrLedgerCorrupt, tenant, err)
		}

		if !a.IPv4.IsValid() || !a.IPv6.IsValid() {
			return nil, fmt.Errorf("%w: entry %q lacks a prefix", ErrLedgerCorrupt, tenant)
		}

		entries[tenant] = a
	}

	return entries, nil
}

func encodeAllocation(a Allocation) (string, error) {
	b, err := json.Marshal(a)
	if err != nil {
		return "", fmt.Errorf("encode allocation: %w", err)
	}

	return string(b), nil
}

// ErrOverlap is returned by CheckDisjoint.
var ErrOverlap = errors.New("tenant prefixes overlap")

// CheckDisjoint returns an error naming the first pair of tenants whose
// prefixes overlap, or nil when every prefix is disjoint from every other.
// Tests and the e2e harness use it as the disjointness oracle.
func CheckDisjoint(allocs map[string]Allocation) error {
	names := make([]string, 0, len(allocs))
	for name := range allocs {
		names = append(names, name)
	}

	sort.Strings(names)

	for i, a := range names {
		for _, b := range names[i+1:] {
			for _, pa := range allocs[a].prefixes() {
				for _, pb := range allocs[b].prefixes() {
					if pa.Overlaps(pb) {
						return fmt.Errorf("%w: %s %s and %s %s", ErrOverlap, a, pa, b, pb)
					}
				}
			}
		}
	}

	return nil
}
