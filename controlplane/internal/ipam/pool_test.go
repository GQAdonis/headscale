package ipam

import (
	"errors"
	"net/netip"
	"testing"
)

func TestDefaultPoolSlots(t *testing.T) {
	p := DefaultPool()
	if err := p.Validate(); err != nil {
		t.Fatalf("default pool invalid: %v", err)
	}

	tests := []struct {
		name   string
		family Family
		index  int
		want   string
	}{
		{name: "v4 first", family: p.IPv4, index: 0, want: "100.64.0.0/22"},
		{name: "v4 second", family: p.IPv4, index: 1, want: "100.64.4.0/22"},
		{name: "v4 last", family: p.IPv4, index: 4095, want: "100.127.252.0/22"},
		{name: "v6 first", family: p.IPv6, index: 0, want: "fd7a:115c:a1e0::/64"},
		{name: "v6 second", family: p.IPv6, index: 1, want: "fd7a:115c:a1e0:1::/64"},
		{name: "v6 last", family: p.IPv6, index: 65535, want: "fd7a:115c:a1e0:ffff::/64"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.family.Slot(tt.index).String(); got != tt.want {
				t.Fatalf("Slot(%d) = %s, want %s", tt.index, got, tt.want)
			}
		})
	}

	if got := p.IPv4.Slots(); got != 4096 {
		t.Errorf("IPv4 slots = %d, want 4096", got)
	}

	if got := p.IPv6.Slots(); got != 65536 {
		t.Errorf("IPv6 slots = %d, want 65536", got)
	}
}

func TestSlotsAreInsidePoolAndRoundTrip(t *testing.T) {
	p := DefaultPool()

	for _, f := range []Family{p.IPv4, p.IPv6} {
		for _, i := range []int{0, 1, 7, 100, f.Slots() - 1} {
			s := f.Slot(i)
			if !f.Prefix.Contains(s.Addr()) || s.Bits() != f.SlotBits {
				t.Fatalf("slot %d = %s not a /%d inside %s", i, s, f.SlotBits, f.Prefix)
			}

			got, ok := f.slotIndex(s)
			if !ok || got != i {
				t.Fatalf("slotIndex(%s) = %d,%v want %d", s, got, ok, i)
			}
		}
	}
}

func TestOverlapping(t *testing.T) {
	f := DefaultPool().IPv4

	tests := []struct {
		name       string
		prefix     string
		wantLo     int
		wantHi     int
		wantInPool bool
	}{
		{name: "single address", prefix: "100.100.100.100/32", wantLo: 2329, wantHi: 2330, wantInPool: true},
		{name: "chromeos /23", prefix: "100.115.92.0/23", wantLo: 3287, wantHi: 3288, wantInPool: true},
		{name: "exact slot", prefix: "100.64.4.0/22", wantLo: 1, wantHi: 2, wantInPool: true},
		{name: "two slots", prefix: "100.64.0.0/21", wantLo: 0, wantHi: 2, wantInPool: true},
		{name: "whole pool", prefix: "100.0.0.0/8", wantLo: 0, wantHi: 4096, wantInPool: true},
		{name: "outside", prefix: "10.0.0.0/8", wantInPool: false},
		{name: "other family", prefix: "fd7a:115c:a1e0::/64", wantInPool: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lo, hi, ok := f.overlapping(netip.MustParsePrefix(tt.prefix))
			if ok != tt.wantInPool {
				t.Fatalf("ok = %v, want %v", ok, tt.wantInPool)
			}

			if ok && (lo != tt.wantLo || hi != tt.wantHi) {
				t.Fatalf("range = [%d,%d), want [%d,%d)", lo, hi, tt.wantLo, tt.wantHi)
			}
		})
	}
}

func TestPoolValidate(t *testing.T) {
	tests := []struct {
		name string
		pool Pool
	}{
		{
			name: "slot larger than pool",
			pool: Pool{
				IPv4: Family{Prefix: netip.MustParsePrefix("100.64.0.0/10"), SlotBits: 8},
				IPv6: DefaultPool().IPv6,
			},
		},
		{
			name: "non canonical",
			pool: Pool{
				IPv4: Family{Prefix: netip.MustParsePrefix("100.64.0.1/10"), SlotBits: 22},
				IPv6: DefaultPool().IPv6,
			},
		},
		{
			name: "too many slots",
			pool: Pool{
				IPv4: Family{Prefix: netip.MustParsePrefix("100.64.0.0/10"), SlotBits: 32},
				IPv6: DefaultPool().IPv6,
			},
		},
		{
			name: "families swapped",
			pool: Pool{IPv4: DefaultPool().IPv6, IPv6: DefaultPool().IPv4},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.pool.Validate(); !errors.Is(err, ErrInvalidPool) {
				t.Fatalf("Validate() = %v, want ErrInvalidPool", err)
			}
		})
	}
}

func TestFingerprint(t *testing.T) {
	const want = "100.64.0.0/10/22,fd7a:115c:a1e0::/48/64"
	if got := DefaultPool().Fingerprint(); got != want {
		t.Fatalf("Fingerprint() = %q, want %q", got, want)
	}
}
