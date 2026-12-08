// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package policy

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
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
	// Domains are not checked for validity right now
	// This might change in the future
	for _, domain := range spec.Domains {
		domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
		if domain == "*" {
			return Rule{}, errors.New("catch all domain is not allowed")
		}
		if domain == "" {
			continue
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
		p, err := parsePortRange(portRange)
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

// Miss sentinels: each leaf wraps errMiss, so errors.Is answers both "is it a
// miss" (errMiss) and "which miss" (errMissNone/errMissPin/errMissPort) directly
var (
	errMiss     = errors.New("rule does not cover target")
	errMissNone = fmt.Errorf("%w: no DOMAINS or CIDRS entry matches", errMiss)
	errMissPin  = fmt.Errorf("%w: resolved address outside RESOLVE_CIDRS or unresolved", errMiss)
	errMissPort = fmt.Errorf("%w: port not in PORTS", errMiss)
)

// missPriority orders misses by specificity, most specific first, so a denial
// message can report the most informative miss across rules
var missPriority = []error{errMissPort, errMissPin, errMissNone}

func mostSpecificMiss(err error) error {
	for _, m := range missPriority {
		if errors.Is(err, m) {
			return m
		}
	}
	return err
}

// missTarget renders a rejected target: `"host" (ip:port)`, a bare `"host"`
// when the name did not resolve, a bare `ip:port` for an IP literal
func missTarget(host string, ip netip.AddrPort) string {
	switch {
	case !ip.Addr().IsValid():
		return fmt.Sprintf("%q", host)
	case host == "":
		return ip.String()
	default:
		return fmt.Sprintf("%q (%s)", host, ip)
	}
}

// check reports nil when the rule covers the target (CIDR or domain branch),
// else the rule name, the target and the joined misses of both branches
func (r Rule) check(hostname string, ip netip.AddrPort) error {
	errIP := r.checkIP(ip)
	if errIP == nil {
		return nil
	}
	errDomain := r.checkDomain(hostname, ip)
	if errDomain == nil {
		return nil
	}
	return fmt.Errorf("rule %s on %s: %w", r.Name, missTarget(hostname, ip), errors.Join(errIP, errDomain))
}

func (r Rule) checkIP(ip netip.AddrPort) error {
	idx := slices.IndexFunc(r.CIDRs, func(prefix netip.Prefix) bool {
		return prefix.Contains(ip.Addr())
	})
	if idx < 0 {
		return errMissNone
	}
	match := slices.ContainsFunc(r.Ports, func(portRange PortRange) bool {
		return portRange.Contains(ip.Port())
	})
	if !match {
		return errMissPort
	}
	return nil
}

func (r Rule) checkDomain(hostname string, ip netip.AddrPort) error {
	idx := slices.IndexFunc(r.Domains, func(domain string) bool {
		return matchDomain(hostname, domain)
	})
	if idx < 0 {
		return errMissNone
	}

	matchPort := slices.ContainsFunc(r.Ports, func(portRange PortRange) bool {
		return portRange.Contains(ip.Port())
	})
	if !matchPort {
		return errMissPort
	}
	if len(r.ResolveCIDRs) > 0 {
		hasIP := slices.ContainsFunc(r.ResolveCIDRs, func(p netip.Prefix) bool {
			return p.Contains(ip.Addr())
		})
		if !hasIP {
			return errMissPin
		}
	}
	return nil
}

// matchDomain is the rule matcher (RFC 9525 style): a bare "example.com"
// matches that host exactly, "*.example.com" covers exactly one subdomain
// label, "**.example.com" subdomains at any depth; a wildcard never matches
// the apex. The legacy host lists use the NO_PROXY-style matchDomainLegacy.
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
	return []netip.Prefix{p}, nil
}

// ParsePortRange parses one port item: "*", a port, or a "lo-hi" range
func ParsePortRange(port string) (PortRange, error) { return parsePortRange(port) }

// AllReserved reports whether every prefix lies inside the reserved floor, which
// the policy denies before the allow gate — an allow rule made only of such
// prefixes can never match
func AllReserved(prefixes []netip.Prefix) bool {
	if len(prefixes) == 0 {
		return false
	}
	for _, p := range prefixes {
		contained := slices.ContainsFunc(reservedRanges, func(r netip.Prefix) bool {
			return r.Bits() <= p.Bits() && r.Contains(p.Addr())
		})
		if !contained {
			return false
		}
	}
	return true
}

func parsePortRange(port string) (PortRange, error) {
	port = strings.TrimSpace(port)
	if port == "*" {
		return PortRange{start: 0, end: 65535}, nil
	}
	return parsePortItem(port)
}
