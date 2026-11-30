// Package ipam allocates each tenant a disjoint IPv4 and IPv6 prefix
// (decision 8a) and records the allocations in a ConfigMap ledger written
// with optimistic concurrency.
package ipam

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// maxSlots bounds the number of slots in a family so the free-slot bitmap
// stays small. The default pools have 4096 (IPv4) and 65536 (IPv6) slots.
const maxSlots = 1 << 20

// Default pool parameters. The slot sizes MUST NOT change after the first
// tenant exists: the ledger records a pool fingerprint and the allocator
// refuses to run against a ledger written with different parameters.
const (
	DefaultIPv4Pool     = "100.64.0.0/10"
	DefaultIPv4SlotBits = 22
	DefaultIPv6Pool     = "fd7a:115c:a1e0::/48"
	DefaultIPv6SlotBits = 64
)

// defaultReserved are ranges headscale never assigns to nodes: the
// Tailscale service IPs (MagicDNS 100.100.100.100 and fd7a:115c:a1e0::53)
// and the ChromeOS VM range 100.115.92.0/23. Slots overlapping them are
// skipped so every tenant receives a full-size, unimpaired prefix.
var defaultReserved = []string{
	"100.100.100.100/32",
	"100.115.92.0/23",
	"fd7a:115c:a1e0::53/128",
}

// ErrInvalidPool is returned when pool parameters are inconsistent.
var ErrInvalidPool = errors.New("invalid address pool")

// Family is one address family's pool, carved into equal-size slots.
type Family struct {
	// Prefix is the pool, for example 100.64.0.0/10.
	Prefix netip.Prefix
	// SlotBits is the prefix length handed to each tenant, for example 22.
	SlotBits int
}

func (f Family) validate() error {
	if !f.Prefix.IsValid() || f.Prefix != f.Prefix.Masked() {
		return fmt.Errorf("%w: pool %s is not a canonical prefix", ErrInvalidPool, f.Prefix)
	}

	if f.SlotBits < f.Prefix.Bits() || f.SlotBits > f.Prefix.Addr().BitLen() {
		return fmt.Errorf("%w: slot /%d does not fit pool %s", ErrInvalidPool, f.SlotBits, f.Prefix)
	}

	if f.SlotBits-f.Prefix.Bits() > 20 {
		return fmt.Errorf("%w: pool %s has more than %d /%d slots", ErrInvalidPool, f.Prefix, maxSlots, f.SlotBits)
	}

	return nil
}

// Slots returns the number of slots in the family.
func (f Family) Slots() int {
	return 1 << (f.SlotBits - f.Prefix.Bits())
}

func (f Family) shift() uint {
	return uint(f.Prefix.Addr().BitLen() - f.SlotBits)
}

// Slot returns slot i. It panics if i is out of range, which is a
// programming error.
func (f Family) Slot(i int) netip.Prefix {
	if i < 0 || i >= f.Slots() {
		panic(fmt.Sprintf("ipam: slot %d out of range [0,%d)", i, f.Slots()))
	}

	base := uint128FromAddr(f.Prefix.Addr())
	offset := uint128{lo: uint64(i)}.shl(f.shift())

	return netip.PrefixFrom(base.add(offset).addr(f.Prefix.Addr().Is4()), f.SlotBits)
}

// overlapping returns the half-open slot index range [lo, hi) that p
// overlaps. ok is false when p does not overlap the pool at all.
func (f Family) overlapping(p netip.Prefix) (lo, hi int, ok bool) {
	p = p.Masked()
	if !p.IsValid() || p.Addr().Is4() != f.Prefix.Addr().Is4() || !f.Prefix.Overlaps(p) {
		return 0, 0, false
	}

	if p.Bits() <= f.Prefix.Bits() {
		return 0, f.Slots(), true
	}

	start := uint128FromAddr(p.Addr()).sub(uint128FromAddr(f.Prefix.Addr())).shr(f.shift())
	lo = int(start.lo) //nolint:gosec // G115: p lies inside f.Prefix, so start < f.Slots(), an int.

	if p.Bits() >= f.SlotBits {
		return lo, lo + 1, true
	}

	return lo, lo + 1<<(f.SlotBits-p.Bits()), true
}

// slotIndex returns the index of p when p is exactly one slot of the family.
func (f Family) slotIndex(p netip.Prefix) (int, bool) {
	if p.Bits() != f.SlotBits || p != p.Masked() {
		return 0, false
	}

	lo, _, ok := f.overlapping(p)

	return lo, ok
}

// Pool is the address space tenants are allocated from.
type Pool struct {
	IPv4 Family
	IPv6 Family
	// Reserved prefixes are never handed out; any slot overlapping one is
	// skipped.
	Reserved []netip.Prefix
}

// DefaultPool returns 100.64.0.0/10 in /22 slots and fd7a:115c:a1e0::/48 in
// /64 slots, with the Tailscale service and ChromeOS ranges reserved.
func DefaultPool() Pool {
	reserved := make([]netip.Prefix, 0, len(defaultReserved))
	for _, s := range defaultReserved {
		reserved = append(reserved, netip.MustParsePrefix(s))
	}

	return Pool{
		IPv4:     Family{Prefix: netip.MustParsePrefix(DefaultIPv4Pool), SlotBits: DefaultIPv4SlotBits},
		IPv6:     Family{Prefix: netip.MustParsePrefix(DefaultIPv6Pool), SlotBits: DefaultIPv6SlotBits},
		Reserved: reserved,
	}
}

// Validate checks that both families are well formed.
func (p Pool) Validate() error {
	if !p.IPv4.Prefix.Addr().Is4() {
		return fmt.Errorf("%w: IPv4 pool %s is not IPv4", ErrInvalidPool, p.IPv4.Prefix)
	}

	if !p.IPv6.Prefix.Addr().Is6() || p.IPv6.Prefix.Addr().Is4In6() {
		return fmt.Errorf("%w: IPv6 pool %s is not IPv6", ErrInvalidPool, p.IPv6.Prefix)
	}

	return errors.Join(p.IPv4.validate(), p.IPv6.validate())
}

// Fingerprint identifies the pool parameters that determine slot
// boundaries. It is stored on the ledger so a later change of slot size is
// detected instead of silently producing overlapping prefixes.
func (p Pool) Fingerprint() string {
	return strings.Join([]string{
		fmt.Sprintf("%s/%d", p.IPv4.Prefix, p.IPv4.SlotBits),
		fmt.Sprintf("%s/%d", p.IPv6.Prefix, p.IPv6.SlotBits),
	}, ",")
}
