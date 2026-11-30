package ipam

import (
	"encoding/binary"
	"math/bits"
	"net/netip"
)

// uint128 is the minimal unsigned 128-bit arithmetic needed to step through
// IPv6 slots. IPv4 addresses use the IPv4-mapped form, so their bits sit in
// the low 32 bits and the same arithmetic applies.
type uint128 struct {
	hi, lo uint64
}

func uint128FromAddr(a netip.Addr) uint128 {
	b := a.As16()

	return uint128{
		hi: binary.BigEndian.Uint64(b[:8]),
		lo: binary.BigEndian.Uint64(b[8:]),
	}
}

func (u uint128) addr(is4 bool) netip.Addr {
	var b [16]byte
	binary.BigEndian.PutUint64(b[:8], u.hi)
	binary.BigEndian.PutUint64(b[8:], u.lo)

	a := netip.AddrFrom16(b)
	if is4 {
		return a.Unmap()
	}

	return a
}

func (u uint128) add(v uint128) uint128 {
	lo, carry := bits.Add64(u.lo, v.lo, 0)
	hi, _ := bits.Add64(u.hi, v.hi, carry)

	return uint128{hi: hi, lo: lo}
}

func (u uint128) sub(v uint128) uint128 {
	lo, borrow := bits.Sub64(u.lo, v.lo, 0)
	hi, _ := bits.Sub64(u.hi, v.hi, borrow)

	return uint128{hi: hi, lo: lo}
}

func (u uint128) shl(n uint) uint128 {
	switch {
	case n == 0:
		return u
	case n >= 128:
		return uint128{}
	case n >= 64:
		return uint128{hi: u.lo << (n - 64)}
	default:
		return uint128{hi: u.hi<<n | u.lo>>(64-n), lo: u.lo << n}
	}
}

func (u uint128) shr(n uint) uint128 {
	switch {
	case n == 0:
		return u
	case n >= 128:
		return uint128{}
	case n >= 64:
		return uint128{lo: u.hi >> (n - 64)}
	default:
		return uint128{hi: u.hi >> n, lo: u.lo>>n | u.hi<<(64-n)}
	}
}
