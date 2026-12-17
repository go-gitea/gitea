// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package policy

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
)

type PortRange struct {
	start uint16
	end   uint16
}

func (p PortRange) String() string {
	switch {
	case p.start == 0 && p.end == 65535:
		return "*"
	case p.start == p.end:
		return strconv.Itoa(int(p.start))
	default:
		return fmt.Sprintf("%d-%d", p.start, p.end)
	}
}

func (p PortRange) Contains(port uint16) bool {
	return port >= p.start && port <= p.end
}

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

type rules []Rule

type (
	AllowList struct{ rules }
	BlockList struct{ rules }
)

// renderList renders items comma-separated in config syntax, so messages can
// quote the entries back the way they are written
func renderList[E fmt.Stringer](items []E) string {
	parts := make([]string, len(items))
	for i := range items {
		parts[i] = items[i].String()
	}
	return strings.Join(parts, ",")
}

// normalizeHost canonicalizes a host for matching: case, spaces, a port
// suffix and a trailing dot
func normalizeHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if hostname, _, err := net.SplitHostPort(host); err == nil {
		host = hostname
	}
	return strings.TrimSuffix(host, ".")
}

// missError joins a rule's branch misses into one denial line, dropping the
// branches without entries
func missError(r Rule, host string, ip netip.AddrPort, errIP, errDom error) error {
	if errors.Is(errIP, errNoEntries) { // a branch without entries can not miss, drop it from the report
		errIP = nil
	}
	if errors.Is(errDom, errNoEntries) {
		errDom = nil
	}
	miss := errors.Join(errIP, errDom)
	if miss == nil { // degenerate rule without DOMAINS and CIDRS
		miss = errMissNone
	} else if errors.Is(errIP, errMissNone) && errors.Is(errDom, errMissNone) {
		miss = errMissNone // both branches missed with the same reason, one line says it
	}
	return fmt.Errorf("rule %s on %s: %w", r.Name, renderTarget(host, ip), miss)
}

// check reports nil when a rule covers the target, else the miss for the denial
// message. A name-only match counts for public and unresolved targets; a
// restricted address needs IP-level coverage (CIDRS, or DOMAINS pinned by
// RESOLVE_CIDRS), so a rebound or internal address can't ride in on a host name.
// A rule that matched by name only is the most informative miss: it names the
// entry to extend, so it outranks the misses of rules that did not match at all.
func (l AllowList) check(host string, ip netip.AddrPort, class addrClass) error {
	var miss error
	nameRule := -1 // the rule that matched by name only, -1 when none did
	for i, r := range l.rules {
		errIP, errDom := r.CheckIP(ip), r.CheckDomain(host, ip)
		switch {
		case errIP == nil, errDom == nil:
			return nil // covered at IP level: a CIDRS entry, or a name pinned by RESOLVE_CIDRS
		case errors.Is(errDom, errNameOnly):
			if class != classRestricted {
				return nil
			}
			nameRule = i
		default:
			if miss == nil {
				miss = missError(r, host, ip, errIP, errDom)
			}
		}
	}
	if nameRule >= 0 {
		return fmt.Errorf("rule %s on %s: %w", l.rules[nameRule].Name, renderTarget(host, ip), errNameOnly)
	}
	if miss == nil { // an empty allow list covers nothing
		return fmt.Errorf("%w %s", errMissNone, renderTarget(host, ip))
	}
	return miss
}

// match returns the deny rule covering the target, nil when none does, so a
// denial can name the rule that tripped. A deny by name applies at any address
// class and regardless of where the name resolves, unlike an allow by name:
// errMissPin is only produced after the name matched, so a RESOLVE_CIDRS pin
// never weakens a deny (the setting layer warns when a deny rule carries one).
func (l BlockList) match(host string, ip netip.AddrPort) *Rule {
	for i := range l.rules {
		if err := l.rules[i].CheckIP(ip); err == nil {
			return &l.rules[i]
		}
		if err := l.rules[i].CheckDomain(host, ip); err == nil || errors.Is(err, errNameOnly) || errors.Is(err, errMissPin) {
			return &l.rules[i]
		}
	}
	return nil
}

// parsePortItem parses "p" or "lo-hi" with 1 <= lo <= hi <= 65535. The parts
// are trimmed, so a bracketed set may be spaced ("[80 | 443]").
func parsePortItem(item string) (PortRange, error) {
	lo, hi, isRange := strings.Cut(item, "-")
	start, err := parsePort(strings.TrimSpace(lo))
	if err != nil {
		return PortRange{}, err
	}
	end := start
	if isRange {
		end, err = parsePort(strings.TrimSpace(hi))
		if err != nil {
			return PortRange{}, err
		}
	}
	if start > end {
		return PortRange{}, fmt.Errorf("reversed port range %q", item)
	}
	return PortRange{start: start, end: end}, nil
}

func parsePort(s string) (uint16, error) {
	p, err := strconv.ParseUint(s, 10, 16)
	if err != nil || p == 0 {
		return 0, fmt.Errorf("invalid port %q", s)
	}
	return uint16(p), nil
}

// DefaultPorts returns the ports a portless rule covers: every port for deny
// rules and lax-mode allow rules, the web ports 80/443 for strict-mode allow rules
func DefaultPorts(mode Mode, isDeny bool) []PortRange {
	if isDeny || mode == Lax {
		return []PortRange{{start: 0, end: 65535}}
	}
	return []PortRange{{start: 80, end: 80}, {start: 443, end: 443}}
}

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

// restrictedHint names the address flavor for denial messages and the built-in
// alias that would allow it, the operator's shortest fix; flavors without an
// alias point at an explicit CIDR
func restrictedHint(ip netip.Addr) string {
	switch {
	case ip.IsLoopback():
		return "a loopback address, allow it with CIDRS = " + AliasLoopback
	case ip.IsPrivate() || cgnatRange.Contains(ip):
		return "a private address, allow it with CIDRS = " + AliasPrivate
	case ip.IsLinkLocalUnicast() && ip.Is4():
		return "a link-local address, allow it with an explicit CIDR"
	case ip.IsLinkLocalUnicast():
		return "an IPv6 link-local address, always denied: dialing it needs a zone and zoned addresses are not allow-listable"
	default:
		return "a restricted address, allow it with an explicit CIDR" // TEST-NET & co, no alias covers them
	}
}

// unmap drops nat64wkp wrapping and unmaps 4in6 addresses
func unmap(ip netip.Addr) netip.Addr {
	if nat64WKP.Contains(ip) {
		b := ip.As16()
		return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
	}
	return ip.Unmap()
}
