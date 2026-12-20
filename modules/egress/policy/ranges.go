// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package policy

import (
	"fmt"
	"net/netip"
	"slices"
	"sync"
)

const (
	AliasPrivate  = "private"
	AliasLoopback = "loopback"
)

var namedRanges = sync.OnceValue(func() map[string][]netip.Prefix {
	base := map[string][]string{
		// private ranges and CGNAT
		AliasPrivate:  {"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7", "100.64.0.0/10"},
		AliasLoopback: {"127.0.0.0/8", "::1/128"},
	}
	out := make(map[string][]netip.Prefix, 2)
	for name, ranges := range base {
		out[name] = make([]netip.Prefix, 0, len(ranges))
		for _, r := range ranges {
			out[name] = append(out[name], netip.MustParsePrefix(r))
		}
	}
	return out
})

type addrClass uint8

const (
	classPublic addrClass = iota
	classRestricted
	classReserved
)

var (
	cgnatRange = netip.MustParsePrefix("100.64.0.0/10") // RFC 6598
	nat64WKP   = netip.MustParsePrefix("64:ff9b::/96")  // RFC 6052 well-known prefix, embeds IPv4 in the last 32 bits
)

// reservedRanges are never dialable, based on https://microsoft.github.io/AntiSSRF/ipaddressranges.html
var reservedRanges = func() (ranges []netip.Prefix) {
	for _, cidr := range []string{
		"0.0.0.0/8",        // "this network"
		"168.63.129.16/32", // Azure WireServer
		"224.0.0.0/4",      // multicast
		"240.0.0.0/4",      // reserved, incl. limited broadcast
		"::/96",            // IPv4-compatible, embeds IPv4
		"::ffff:0:0:0/96",  // IPv4-translated, embeds IPv4; unreachable via classifyAddr (unmap decodes 4in6 first), kept for AllReserved
		"64:ff9b::/96",     // wkp NAT64, same: unmap decodes it first
		"64:ff9b:1::/48",   // local-use NAT64 (RFC 8215): embedded v4 not decodable here, so hard-denied — such networks can not reach IPv4 through this prefix, even allowed
		"2001::/32",        // Teredo, embeds IPv4
		"2002::/16",        // 6to4, embeds IPv4
		"ff00::/8",         // multicast
	} {
		ranges = append(ranges, netip.MustParsePrefix(cidr))
	}
	return ranges
}()

// restrictedRanges are dialable if they have been explicitly allowed.
var restrictedRanges = func() (ranges []netip.Prefix) {
	for _, cidr := range []string{
		"192.0.0.0/24",      // IETF protocol assignments
		"192.0.2.0/24",      // TEST-NET-1
		"192.31.196.0/24",   // AS112
		"192.52.193.0/24",   // AMT
		"192.88.99.0/24",    // 6to4 relay anycast, deprecated (RFC 7526); allow-able, it embeds nothing
		"192.175.48.0/24",   // AS112
		"198.18.0.0/15",     // benchmarking
		"198.51.100.0/24",   // TEST-NET-2
		"203.0.113.0/24",    // TEST-NET-3
		"100::/64",          // discard-only
		"100:0:0:1::/64",    // dummy
		"2001::/23",         // IETF protocol assignments
		"2001:db8::/32",     // documentation
		"2620:4f:8000::/48", // AS112
		"3fff::/20",         // documentation
		"5f00::/16",         // SRv6 SIDs
		"fec0::/10",         // site-local
	} {
		ranges = append(ranges, netip.MustParsePrefix(cidr))
	}
	return ranges
}()

// classifyAddr reports the class of a canonical address: unmapped and without
// a zone, checkAddr strips both before calling (prefix floors never match
// zoned addresses). An unresolved host name (invalid address) is classPublic:
// lax lets it through here and the dial-time check re-classifies the resolved
// address, strict requires a name match in the allow list.
func classifyAddr(ip netip.Addr) addrClass {
	if !ip.IsValid() {
		return classPublic
	}
	switch {
	case !ip.IsLoopback() && inRange(reservedRanges, ip): // loopback stays allow-listable, "::/96" would otherwise reserve ::1
		return classReserved
	case ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || cgnatRange.Contains(ip) || inRange(restrictedRanges, ip):
		return classRestricted
	}
	return classPublic
}

func inRange(p []netip.Prefix, ip netip.Addr) bool {
	return slices.ContainsFunc(p, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// restrictedHint names the address flavor for denial messages and suggests the
// allow fix; private ranges get the address itself as a host route rather than
// the broad private alias, which would allow every private range at once
func restrictedHint(ip netip.Addr) string {
	switch {
	case ip.IsLoopback():
		return "a loopback address, allow it with CIDRS = " + AliasLoopback
	case ip.IsPrivate():
		return fmt.Sprintf("a private address, allow it with CIDRS = %s", netip.PrefixFrom(ip, ip.BitLen()))
	case cgnatRange.Contains(ip):
		return fmt.Sprintf("a CGNAT address, allow it with CIDRS = %s", netip.PrefixFrom(ip, ip.BitLen()))
	case ip.IsLinkLocalUnicast() && ip.Is4():
		return "a link-local address, allow it with an explicit CIDR"
	case ip.IsLinkLocalUnicast():
		return "an IPv6 link-local address, always denied: dialing it needs a zone and zoned addresses are not allow-listable"
	default:
		return "a restricted address, allow it with an explicit CIDR" // TEST-NET & co, no alias covers them
	}
}

// unmap drops NAT64 WKP wrapping and unmaps 4in6 addresses
func unmap(ip netip.Addr) netip.Addr {
	if nat64WKP.Contains(ip) {
		b := ip.As16()
		return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
	}
	return ip.Unmap()
}
