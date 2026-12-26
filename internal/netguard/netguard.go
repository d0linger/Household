// Package netguard holds the one address policy for outbound connections to
// third-party services: Open Food Facts lookups, recipe page imports and Web
// Push delivery all connect only to addresses it accepts.
package netguard

import "net/netip"

// reserved lists special-purpose ranges that netip's IsGlobalUnicast,
// IsPrivate, IsLoopback and IsLinkLocal* checks do not cover: "this network",
// shared address space, IETF protocol assignments, documentation, benchmarking,
// relays, translation prefixes, multicast and reserved space, deprecated
// IPv4-compatible and site-local IPv6, and SRv6 SIDs.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("::/96"), netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("100::/64"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
	netip.MustParsePrefix("5f00::/16"), netip.MustParsePrefix("fec0::/10"),
}

// globalUnicast6 is the only IPv6 block IANA allocates for global unicast.
var globalUnicast6 = netip.MustParsePrefix("2000::/3")

// PublicAddress reports whether an outbound client may connect to address: a
// global unicast address outside private, loopback, link-local and the
// reserved special-purpose ranges. An IPv4-mapped IPv6 address is judged by
// its IPv4 address. Addresses with a zone are never public.
func PublicAddress(address netip.Addr) bool {
	if !address.IsValid() || address.Zone() != "" {
		return false
	}
	address = address.Unmap()
	if !address.IsGlobalUnicast() || address.IsPrivate() || address.IsLoopback() || address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() {
		return false
	}
	if address.Is6() && !globalUnicast6.Contains(address) {
		return false
	}
	for _, prefix := range reserved {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}
