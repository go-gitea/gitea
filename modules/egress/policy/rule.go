// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package policy

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Rule struct {
	Name         string
	Domains      []string
	CIDRs        []netip.Prefix
	ResolveCIDRs []netip.Prefix
	Ports        []PortRange
}

// RuleSpec is the raw content of one [egress.allow.<name>]/[egress.deny.<name>]
// section: Name is the <name> part of the section, the slices are the comma
// separated key values, unparsed
type RuleSpec struct {
	Name         string
	Domains      []string
	CIDRs        []string
	ResolveCIDRs []string
	Ports        []string
}

func NewRule(spec RuleSpec) (Rule, error) {
	rule := Rule{
		Name: spec.Name,
	}
	for _, pattern := range spec.Domains {
		domain, err := parseDomainPattern(pattern)
		if err != nil {
			return Rule{}, err
		}
		if domain == "" {
			continue // blank entries from trailing commas
		}
		rule.Domains = append(rule.Domains, domain)
	}
	for _, cidr := range spec.CIDRs {
		if cidr == "" {
			continue
		}
		p, err := parseCIDROrAlias(cidr)
		if err != nil {
			return Rule{}, err
		}
		rule.CIDRs = append(rule.CIDRs, p...)
	}
	for _, cidr := range spec.ResolveCIDRs {
		if cidr == "" {
			continue
		}
		p, err := parseCIDROrAlias(cidr)
		if err != nil {
			return Rule{}, err
		}
		rule.ResolveCIDRs = append(rule.ResolveCIDRs, p...)
	}

	for _, portRange := range spec.Ports {
		if portRange == "" {
			continue
		}
		p, err := ParsePortRange(portRange)
		if err != nil {
			return Rule{}, err
		}
		rule.Ports = append(rule.Ports, p)
	}

	if len(rule.ResolveCIDRs) > 0 && len(rule.Domains) == 0 {
		return Rule{}, errors.New("RESOLVE_CIDRS needs DOMAINS")
	}
	if len(rule.Domains) == 0 && len(rule.CIDRs) == 0 {
		return Rule{}, errors.New("rule contains no actionable rules")
	}
	return rule, nil
}

// parseDomainPattern canonicalizes and validates one DOMAINS entry. A blank
// entry (from a trailing comma) yields "" and no error; anything that can
// never match a resolved host name is rejected instead of silently never
// matching.
func parseDomainPattern(pattern string) (string, error) {
	domain := canonicalName(pattern)
	if domain == "" {
		return "", nil
	}
	if domain == "*" {
		return "", errors.New("catch all domain is not allowed")
	}
	// a host name never contains these: they mark an address or a port spec in the wrong key, or a dead pattern
	if strings.ContainsAny(domain, ":/") {
		return "", fmt.Errorf("domain %q contains '/' or ':', addresses and ports belong in CIDRS/PORTS", domain)
	}
	if _, err := netip.ParseAddr(domain); err == nil {
		return "", fmt.Errorf("domain %q is an IP address, use CIDRS instead", domain)
	}
	if numericHost(domain) {
		return "", fmt.Errorf("domain %q looks like an IP address but is not a valid one", domain)
	}
	if strings.HasPrefix(domain, ".") {
		return "", fmt.Errorf("domain %q: a leading dot is legacy list syntax and would never match, use a \"*.\" or \"**.\" prefix", domain)
	}
	if strings.Contains(domain, "..") {
		return "", fmt.Errorf("domain %q has an empty label, which can never match a resolved host name", domain)
	}
	if strings.Contains(domain, "*") {
		// the only legal wildcards are the "*." and "**." prefixes; a "*"
		// anywhere else can never match a resolved host name
		rest, ok := strings.CutPrefix(domain, "**.")
		if !ok {
			rest, ok = strings.CutPrefix(domain, "*.")
		}
		if !ok || strings.Contains(rest, "*") {
			return "", fmt.Errorf("domain %q: a wildcard is only allowed as a \"*.\" or \"**.\" prefix", domain)
		}
	}
	if !validDomainChars(domain) {
		return "", fmt.Errorf("domain %q: glob metacharacters, spaces and non-ASCII runes can never match a resolved host name, use punycode for IDN names", domain)
	}
	return domain, nil
}

// Miss sentinels: each leaf wraps errMiss, so errors.Is answers both "is it a
// miss" (errMiss) and "which miss" directly. The context (which entries were
// involved) is added where the miss is produced, so denials quote it back.
// errNoEntries is not a miss: the branch has no entries and does not apply.
var (
	errMiss      = errors.New("not covered")
	errNoEntries = errors.New("branch has no entries")
	errNameOnly  = fmt.Errorf("%w: matched by name only, a non-public address needs a CIDRS or RESOLVE_CIDRS entry", errMiss)
	errMissNone  = fmt.Errorf("%w: no DOMAINS or CIDRS entry matches", errMiss)
	errMissPin   = fmt.Errorf("%w: wrong resolve pin", errMiss)
	errMissPort  = fmt.Errorf("%w: wrong port", errMiss)
)

// CheckIP reports whether the CIDRS branch covers the address: nil when it
// does, errNoEntries when the rule has no CIDRS, else the miss. A rule with no
// PORTS covers every port; the setting and policy layers fill the mode default,
// this is the fallback for programmatically built rules.
func (r Rule) CheckIP(ip netip.AddrPort) error {
	if len(r.CIDRs) == 0 {
		return errNoEntries
	}
	if !slices.ContainsFunc(r.CIDRs, func(prefix netip.Prefix) bool {
		return prefix.Contains(ip.Addr())
	}) {
		return errMissNone
	}
	if len(r.Ports) > 0 && !slices.ContainsFunc(r.Ports, func(portRange PortRange) bool {
		return portRange.Contains(ip.Port())
	}) {
		return fmt.Errorf("%w: %d is not in PORTS %s", errMissPort, ip.Port(), renderList(r.Ports))
	}
	return nil
}

// CheckDomain reports whether the DOMAINS branch covers the target: nil when
// the name matched and a RESOLVE_CIDRS pin covers the resolved address,
// errNameOnly when the name matched but no pin vouches for the address,
// errNoEntries when the rule has no DOMAINS, else the miss. A rule with no
// PORTS covers every port, see CheckIP.
func (r Rule) CheckDomain(hostname string, ip netip.AddrPort) error {
	if len(r.Domains) == 0 {
		return errNoEntries
	}
	if !slices.ContainsFunc(r.Domains, func(domain string) bool {
		return matchDomain(hostname, domain)
	}) {
		return errMissNone
	}
	if len(r.Ports) > 0 && !slices.ContainsFunc(r.Ports, func(portRange PortRange) bool {
		return portRange.Contains(ip.Port())
	}) {
		return fmt.Errorf("%w: %d is not in PORTS %s", errMissPort, ip.Port(), renderList(r.Ports))
	}
	if len(r.ResolveCIDRs) == 0 {
		return errNameOnly
	}
	if !slices.ContainsFunc(r.ResolveCIDRs, func(p netip.Prefix) bool {
		return p.Contains(ip.Addr())
	}) {
		if !ip.Addr().IsValid() { // a pin is only checkable with a resolved address, an unresolved name fails closed
			return fmt.Errorf("%w: %q did not resolve, RESOLVE_CIDRS %s can not be checked", errMissPin, hostname, renderList(r.ResolveCIDRs))
		}
		return fmt.Errorf("%w: resolved %s is outside RESOLVE_CIDRS %s", errMissPin, ip.Addr(), renderList(r.ResolveCIDRs))
	}
	return nil
}

// String renders the rule in config syntax, so warnings and denial messages can
// quote it back: "DOMAINS=a.com CIDRS=10.0.0.0/8 PORTS=80-90"
func (r Rule) String() string {
	var parts []string
	if len(r.Domains) > 0 {
		parts = append(parts, "DOMAINS="+strings.Join(r.Domains, ","))
	}
	if len(r.CIDRs) > 0 {
		parts = append(parts, "CIDRS="+renderList(r.CIDRs))
	}
	if len(r.ResolveCIDRs) > 0 {
		parts = append(parts, "RESOLVE_CIDRS="+renderList(r.ResolveCIDRs))
	}
	if len(r.Ports) > 0 {
		parts = append(parts, "PORTS="+renderList(r.Ports))
	}
	return strings.Join(parts, " ")
}

// validDomainChars reports whether every rune of a domain pattern can appear
// in a resolved host name: glob metacharacters beyond the documented wildcard
// prefixes, spaces and non-ASCII runes are rejected instead of silently never
// matching (IDN names must be given as punycode). '*' is validated separately
// as a prefix, '/' and ':' have their own errors above.
func validDomainChars(s string) bool {
	for _, r := range s {
		switch r {
		case '?', '[', ']', '\\', ' ':
			return false
		}
		if r >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// matchDomain is the rule matcher (RFC 9525 style): a bare "example.com"
// matches that host exactly, "*.example.com" covers exactly one subdomain
// label, "**.example.com" subdomains at any depth; a wildcard never matches
// the apex.
func matchDomain(hostname, pattern string) bool {
	switch {
	case pattern == hostname:
		return true
	case strings.HasPrefix(pattern, "**."):
		suffix := pattern[2:]
		if !strings.HasSuffix(hostname, suffix) {
			return false
		}
		prefix := strings.TrimSuffix(hostname, suffix)
		return prefix != "" && !strings.HasPrefix(prefix, ".")
	case strings.HasPrefix(pattern, "*."):
		suffix := pattern[1:]
		if !strings.HasSuffix(hostname, suffix) {
			return false
		}
		prefix := strings.TrimSuffix(hostname, suffix)
		return prefix != "" && !strings.Contains(prefix, ".")
	default:
		return false
	}
}

func parseCIDROrAlias(cidrOrAlias string) ([]netip.Prefix, error) {
	cidrOrAlias = strings.ToLower(strings.TrimSpace(cidrOrAlias))
	if list, ok := namedRanges()[cidrOrAlias]; ok {
		return list, nil
	}
	p, err := netip.ParsePrefix(cidrOrAlias)
	if err != nil {
		return nil, err
	}
	if p.Bits() == 0 {
		return nil, fmt.Errorf("catch-all CIDR %q covers every address and is not allowed", cidrOrAlias)
	}
	if masked := p.Masked(); masked != p {
		return nil, fmt.Errorf("invalid CIDR %q: host bits must be zero, use %q", cidrOrAlias, masked)
	}
	if ip := unmap(p.Addr()); ip != p.Addr() && p.Bits() > 96 {
		p = netip.PrefixFrom(ip, p.Bits()-96) // targets are matched in their IPv4 form
	}
	return []netip.Prefix{p}, nil
}

// numericHost reports whether the last label is a number: no DNS name ends in one, but resolvers read such hosts,
// eg "127.1" or "0x7f000001", as IPv4 addresses
func numericHost(host string) bool {
	host = strings.ToLower(strings.TrimRight(host, "."))
	last := host[strings.LastIndexByte(host, '.')+1:]
	if hex, ok := strings.CutPrefix(last, "0x"); ok {
		return strings.Trim(hex, "0123456789abcdef") == ""
	}
	return last != "" && strings.Trim(last, "0123456789") == ""
}

// canonicalName returns the one canonical form of a host name or domain
// pattern: lowercase, no surrounding spaces, no trailing dots
func canonicalName(s string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(s), "."))
}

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

// ParsePortRange parses one port item: "*", a port, or a "lo-hi" range
func ParsePortRange(port string) (PortRange, error) {
	port = strings.TrimSpace(port)
	if port == "*" {
		return PortRange{start: 0, end: 65535}, nil
	}
	return parsePortItem(port)
}

// AllReserved reports whether every prefix lies inside the reserved floor, which
// the policy denies before the allow gate — an allow rule made only of such
// prefixes can never match
func AllReserved(prefixes []netip.Prefix) bool {
	if len(prefixes) == 0 {
		return false
	}
	for _, p := range prefixes {
		if p.Contains(netip.IPv6Loopback()) { // inside the reserved ::/96, but classifyAddr exempts it
			return false
		}
		contained := slices.ContainsFunc(reservedRanges, func(r netip.Prefix) bool {
			return r.Bits() <= p.Bits() && r.Contains(p.Addr())
		})
		if !contained {
			return false
		}
	}
	return true
}
