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

// check reports nil when a rule covers the target, else the denial reason.
// A name-only match counts for public and unresolved targets; a restricted
// address needs IP-level coverage (CIDRS, or DOMAINS pinned by RESOLVE_CIDRS),
// so a rebound or internal address can't ride in on a host name.
// The denial names the first specific rejection (a port, pin or name-only
// mismatch — a rule that almost matched); when every rule missed entirely,
// a generic message is returned.
func (l AllowList) check(host string, ip netip.AddrPort, class addrClass) error {
	var specific error
	for _, r := range l.rules {
		errIP, errDom := r.CheckIP(ip), r.CheckDomain(host, ip)
		if errIP == nil || errDom == nil {
			return nil // covered at IP level: a CIDRS entry, or a name pinned by RESOLVE_CIDRS
		}
		if errors.Is(errDom, errNameOnly) && class != classRestricted {
			return nil // a name match suffices for public and unresolved targets
		}
		if specific == nil {
			for _, err := range []error{errIP, errDom} {
				if err != nil && !errors.Is(err, errNoEntries) && !errors.Is(err, errMissNone) {
					specific = fmt.Errorf("rule %s on %s: %w", r.Name, renderTarget(host, ip), err)
					break
				}
			}
		}
	}
	if specific != nil {
		return specific
	}
	return fmt.Errorf("%w %s", errMissNone, renderTarget(host, ip))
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
