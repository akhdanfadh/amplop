// Package clientprefix decides which addresses count as one client in a
// limit: an IPv4 address alone, or an IPv6 /64.
//
// DESIGN: an IPv6 connection usually gets a whole /64 block, so one host can
// give every request a new address within it. Counting the block keeps such
// a host one client.
package clientprefix

import (
	"errors"
	"net/netip"
)

// ErrInvalid means an address names no client: it is the zero [netip.Addr].
var ErrInvalid = errors.New("invalid client address")

// ipv6Bits is the IPv6 prefix one client is counted by.
const ipv6Bits = 64

// Parse returns the prefix addr counts as: an IPv4 address alone, also when
// written as an IPv4-mapped IPv6 address, or its IPv6 /64, without a zone.
// It returns [ErrInvalid] for the zero address.
func Parse(addr netip.Addr) (netip.Prefix, error) {
	// A zero address would put every such caller in one shared count.
	if !addr.IsValid() {
		return netip.Prefix{}, ErrInvalid
	}
	addr = addr.Unmap().WithZone("")
	if addr.Is4() {
		return netip.PrefixFrom(addr, addr.BitLen()), nil
	}
	return netip.PrefixFrom(addr, ipv6Bits).Masked(), nil
}
