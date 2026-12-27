package netguard

import (
	"net/netip"
	"testing"
)

func TestPublicAddress(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		address netip.Addr
		want    bool
	}{
		{"public IPv4", netip.MustParseAddr("1.1.1.1"), true},
		{"public IPv4 example", netip.MustParseAddr("93.184.216.34"), true},
		{"public IPv6", netip.MustParseAddr("2606:4700:4700::1111"), true},
		{"public IPv4 mapped into IPv6", netip.MustParseAddr("::ffff:8.8.8.8"), true},
		{"invalid", netip.Addr{}, false},
		{"unspecified IPv4", netip.MustParseAddr("0.0.0.0"), false},
		{"this network", netip.MustParseAddr("0.1.2.3"), false},
		{"private 10/8", netip.MustParseAddr("10.0.0.1"), false},
		{"private 172.16/12", netip.MustParseAddr("172.16.0.1"), false},
		{"private 192.168/16", netip.MustParseAddr("192.168.1.1"), false},
		{"loopback", netip.MustParseAddr("127.0.0.1"), false},
		{"link-local metadata", netip.MustParseAddr("169.254.169.254"), false},
		{"shared address space", netip.MustParseAddr("100.64.1.1"), false},
		{"IETF protocol assignments", netip.MustParseAddr("192.0.0.8"), false},
		{"documentation TEST-NET-1", netip.MustParseAddr("192.0.2.1"), false},
		{"6to4 relay anycast", netip.MustParseAddr("192.88.99.1"), false},
		{"benchmarking", netip.MustParseAddr("198.18.0.1"), false},
		{"documentation TEST-NET-2", netip.MustParseAddr("198.51.100.1"), false},
		{"documentation TEST-NET-3", netip.MustParseAddr("203.0.113.1"), false},
		{"multicast", netip.MustParseAddr("224.0.0.1"), false},
		{"reserved", netip.MustParseAddr("240.1.2.3"), false},
		{"broadcast", netip.MustParseAddr("255.255.255.255"), false},
		{"mapped loopback", netip.MustParseAddr("::ffff:127.0.0.1"), false},
		{"mapped private", netip.MustParseAddr("::ffff:10.0.0.1"), false},
		{"unspecified IPv6", netip.MustParseAddr("::"), false},
		{"loopback IPv6", netip.MustParseAddr("::1"), false},
		{"IPv4-compatible loopback", netip.MustParseAddr("::7f00:1"), false},
		{"NAT64 well-known prefix", netip.MustParseAddr("64:ff9b::a9fe:a9fe"), false},
		{"NAT64 local-use prefix", netip.MustParseAddr("64:ff9b:1::1"), false},
		{"discard-only prefix", netip.MustParseAddr("100::1"), false},
		{"TEREDO", netip.MustParseAddr("2001::1"), false},
		{"benchmarking IPv6", netip.MustParseAddr("2001:2::1"), false},
		{"ORCHIDv2", netip.MustParseAddr("2001:20::1"), false},
		{"documentation IPv6", netip.MustParseAddr("2001:db8::1"), false},
		{"6to4", netip.MustParseAddr("2002:7f00:1::"), false},
		{"documentation 3fff::/20", netip.MustParseAddr("3fff::1"), false},
		{"SRv6 SIDs", netip.MustParseAddr("5f00::1"), false},
		{"outside 2000::/3", netip.MustParseAddr("4000::1"), false},
		{"unique local", netip.MustParseAddr("fc00::1"), false},
		{"link-local IPv6", netip.MustParseAddr("fe80::1"), false},
		{"site-local", netip.MustParseAddr("fec0::1"), false},
		{"multicast IPv6", netip.MustParseAddr("ff02::1"), false},
		{"zoned link-local", netip.MustParseAddr("fe80::1%eth0"), false},
		{"zoned public IPv6", netip.MustParseAddr("2606:4700:4700::1111%eth0"), false},
		{"zoned mapped public IPv4", netip.MustParseAddr("::ffff:8.8.8.8%eth0"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := PublicAddress(tc.address); got != tc.want {
				t.Fatalf("PublicAddress(%v) = %v, want %v", tc.address, got, tc.want)
			}
		})
	}
}
