// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package policy

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
)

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

// normalizeHost canonicalizes a host for matching: a port suffix, then the
// shared canonicalName form (case, spaces, trailing dots)
func normalizeHost(host string) string {
	if hostname, _, err := net.SplitHostPort(strings.TrimSpace(host)); err == nil {
		host = hostname
	}
	return canonicalName(host)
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
