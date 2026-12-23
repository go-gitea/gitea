// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package policy

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ruleList builds one rule per comma separated entry: named ranges and CIDRs go
// to CIDRS, everything else is a DOMAINS pattern
func ruleList(t *testing.T, list string) []Rule {
	t.Helper()
	var out []Rule
	for entry := range strings.SplitSeq(list, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		spec := RuleSpec{Name: "test", Ports: []string{"*"}}
		if _, err := parseCIDROrAlias(entry); err == nil {
			spec.CIDRs = []string{entry}
		} else {
			spec.Domains = []string{entry}
		}
		r, err := NewRule(spec)
		require.NoError(t, err)
		out = append(out, r)
	}
	return out
}

func TestCheckAddr(t *testing.T) {
	for _, tc := range []struct {
		name, allow, block, host, ip string
		strict, want                 bool
	}{
		// lax mode exempts public and unresolved targets, restricted ones need an allow entry
		{name: "empty lists allow public", host: "github.com", ip: "8.8.8.8", want: true},
		{name: "empty lists deny private", ip: "10.0.0.5"},
		{name: "lax exempts public despite allow list", allow: "example.com", host: "other.com", ip: "8.8.8.8", want: true},
		{name: "lax exempts unresolved despite allow list", allow: "example.com", host: "other.com", want: true},
		{name: "block unresolved", block: "evil.example.com", host: "evil.example.com"},
		{name: "block host", block: "evil.example.com", host: "evil.example.com", ip: "8.8.8.8"},
		{name: "block cidr", block: "127.0.0.0/8", ip: "127.0.0.1"},
		{name: "block ipv4-mapped", block: "loopback", ip: "::ffff:127.0.0.1"},
		{name: "block nat64 by cidr", block: "10.0.0.0/8", ip: "64:ff9b::a00:1"},
		{name: "allow loopback", allow: "loopback", ip: "127.0.0.1", want: true},
		{name: "allow host", allow: "example.com", host: "example.com", ip: "8.8.8.8", want: true},
		{name: "allow cidr", allow: "10.0.0.0/8", ip: "10.0.0.5", want: true},
		{name: "block overrides allow", allow: "10.0.0.0/8", block: "10.0.0.5/32", ip: "10.0.0.5"},
		{name: "non cloud link-local is default denied", ip: "::ffff:169.254.1.2"},
		{name: "link-local allowed by cidr", allow: "169.254.0.0/16", ip: "169.254.169.254", want: true},
		{name: "link-local allowed ipv4-mapped", allow: "169.254.0.0/16", ip: "::ffff:169.254.169.254", want: true},
		{name: "restricted range allowed by cidr", allow: "192.0.0.0/24", ip: "192.0.0.192", want: true},
		{name: "ula metadata allowed by private", allow: "private", ip: "fd00:ec2::254", want: true},
		{name: "reserved denied despite allow", allow: "168.63.129.16/32", ip: "168.63.129.16"},
		{name: "reserved denied ipv4-mapped", allow: "168.63.129.16/32", ip: "::ffff:168.63.129.16"},
		{name: "nat64 reserved denied despite allow", allow: "64:ff9b::/96", ip: "64:ff9b::a9fe:a9fe"},
		{name: "teredo reserved denied despite allow", allow: "2001::/23", ip: "2001::1"},
		{name: "local gate ignores host", allow: "example.com", host: "example.com", ip: "10.0.0.5"},
		{name: "local gate accepts builtin", allow: "private", ip: "100.64.0.1", want: true},
		{name: "local gate accepts cidr", allow: "10.0.0.0/24", ip: "10.0.0.5", want: true},
		// strict mode requires every target to match the allow list, an empty list denies all
		{name: "strict denies public with empty list", ip: "8.8.8.8", strict: true},
		{name: "strict denies unresolved with empty list", host: "example.com", strict: true},
		{name: "strict allows unresolved host", allow: "example.com", host: "example.com", strict: true, want: true},
		{name: "strict rejects unlisted public", allow: "loopback", ip: "8.8.8.8", strict: true},
		{name: "strict rejects unmatched host", allow: "example.com", host: "other.com", ip: "8.8.8.8", strict: true},
		{name: "strict allows matched host", allow: "example.com", host: "example.com", ip: "8.8.8.8", strict: true, want: true},
		{name: "strict block overrides allow", allow: "10.0.0.0/8", block: "10.0.0.5/32", ip: "10.0.0.5", strict: true},
		{name: "strict reserved denied despite allow", allow: "168.63.129.16/32", ip: "168.63.129.16", strict: true},
		{name: "strict link-local allowed by cidr", allow: "169.254.0.0/16", ip: "169.254.169.254", strict: true, want: true},
		{name: "strict local gate ignores host", allow: "example.com", host: "example.com", ip: "10.0.0.5", strict: true},
		{name: "strict local gate accepts builtin", allow: "private", ip: "100.64.0.1", strict: true, want: true},
	} {
		opts := []Option{WithAllowRules(ruleList(t, tc.allow), "test.ALLOWED"), WithBlockRules(ruleList(t, tc.block), "test.BLOCKED")}
		var addr netip.Addr
		if tc.ip != "" {
			addr = netip.MustParseAddr(tc.ip)
		}
		mode := Lax
		if tc.strict {
			mode = Strict
		}
		err := NewPolicy("test", mode, opts...).checkAddr(tc.host, netip.AddrPortFrom(addr, 80))
		assert.Equal(t, tc.want, err == nil, "%s (%s): %v", tc.name, tc.ip, err)
	}
}

// a RESOLVE_CIDRS pin never weakens a deny: the name match denies regardless
// of where the name resolves, unlike an allow rule where the pin is an AND
// condition (the setting layer warns when a deny rule carries one)
func TestBlockIgnoresResolvePin(t *testing.T) {
	pinRule, err := NewRule(RuleSpec{Name: "hosts", Domains: []string{"evil.com"}, ResolveCIDRs: []string{"10.50.0.0/16"}, Ports: []string{"*"}})
	require.NoError(t, err)
	p := NewPolicy("test", Lax, WithBlockRules([]Rule{pinRule}, "k"))
	assert.ErrorIs(t, p.checkAddr("evil.com", netip.MustParseAddrPort("10.50.1.2:80")), ErrDenied, "resolved inside the pin")
	assert.ErrorIs(t, p.checkAddr("evil.com", netip.MustParseAddrPort("8.8.8.8:80")), ErrDenied, "resolved outside the pin still denies")
	assert.ErrorIs(t, p.checkAddr("evil.com", netip.AddrPort{}), ErrDenied, "unresolved name still denies")
	assert.NoError(t, p.checkAddr("other.com", netip.MustParseAddrPort("8.8.8.8:80")), "a different name is not denied")
}

// denial messages are a maintained feature: the snapshot pins the exact wording,
// so a refactor can not silently degrade the "why" an operator gets
func TestDenialMessages(t *testing.T) {
	portRule, err := NewRule(RuleSpec{Name: "gitlab", CIDRs: []string{"10.0.0.0/8"}, Ports: []string{"443"}})
	require.NoError(t, err)
	pinRule, err := NewRule(RuleSpec{Name: "hosts", Domains: []string{"example.com"}, ResolveCIDRs: []string{"10.50.0.0/16"}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name   string
		policy *Policy
		host   string
		ip     string
		want   string
	}{
		{
			name:   "blocked by name",
			policy: NewPolicy("webhook", Lax, WithBlockRules(ruleList(t, "evil.com"), "migrations.BLOCKED_HOST_LIST")),
			host:   "evil.com",
			want:   `denied by egress policy: webhook can not call blocked HTTP servers (check your migrations.BLOCKED_HOST_LIST setting), deny 'evil.com', matched by rule "test"`,
		},
		{
			name:   "reserved address",
			policy: NewPolicy("migrations", Lax),
			ip:     "224.0.0.1",
			want:   "denied by egress policy: migrations can not call reserved addresses, deny '224.0.0.1:80'",
		},
		{
			name:   "deprecated 6to4 anycast is restricted, not reserved",
			policy: NewPolicy("migrations", Lax),
			ip:     "192.88.99.1",
			want:   "denied by egress policy: migrations needs an explicit IP allow entry (a restricted address, allow it with an explicit CIDR), deny '192.88.99.1:80': not covered: no DOMAINS or CIDRS entry matches 192.88.99.1:80",
		},
		{
			name:   "name-only match on a private address",
			policy: NewPolicy("webhook", Lax, WithAllowRules(ruleList(t, "example.com"), "")),
			host:   "example.com",
			ip:     "10.0.0.5",
			want:   "denied by egress policy: webhook needs an explicit IP allow entry (a private address, allow it with CIDRS = 10.0.0.5/32), deny 'example.com(10.0.0.5:80)': rule test on example.com(10.0.0.5:80): not covered: matched by name only, a non-public address needs a CIDRS or RESOLVE_CIDRS entry",
		},
		{
			name:   "private address no rule comes close",
			policy: NewPolicy("webhook", Lax, WithAllowRules(ruleList(t, "other.com"), "")),
			ip:     "10.0.0.5",
			want:   "denied by egress policy: webhook needs an explicit IP allow entry (a private address, allow it with CIDRS = 10.0.0.5/32), deny '10.0.0.5:80': not covered: no DOMAINS or CIDRS entry matches 10.0.0.5:80",
		},
		{
			name:   "empty allow list",
			policy: NewPolicy("webhook", Lax),
			ip:     "10.0.0.5",
			want:   "denied by egress policy: webhook needs an explicit IP allow entry (a private address, allow it with CIDRS = 10.0.0.5/32), deny '10.0.0.5:80': not covered: no DOMAINS or CIDRS entry matches 10.0.0.5:80",
		},
		{
			name:   "strict rejects an unlisted public target",
			policy: NewPolicy("webhook", Strict, WithAllowRules(ruleList(t, "example.com"), "security.ALLOWED_HOST_LIST")),
			host:   "other.com",
			ip:     "8.8.8.8",
			want:   "denied by egress policy: webhook can only call allowed HTTP servers (check your security.ALLOWED_HOST_LIST setting), deny 'other.com(8.8.8.8:80)': not covered: no DOMAINS or CIDRS entry matches other.com(8.8.8.8:80)",
		},
		{
			name:   "port outside PORTS",
			policy: NewPolicy("webhook", Lax, WithAllowRules([]Rule{portRule}, "")),
			ip:     "10.0.0.5",
			want:   "denied by egress policy: webhook needs an explicit IP allow entry (a private address, allow it with CIDRS = 10.0.0.5/32), deny '10.0.0.5:80': rule gitlab on 10.0.0.5:80: not covered: wrong port: 80 is not in PORTS 443",
		},
		{
			name:   "resolved address outside RESOLVE_CIDRS",
			policy: NewPolicy("webhook", Lax, WithAllowRules([]Rule{pinRule}, "")),
			host:   "example.com",
			ip:     "10.0.0.5",
			want:   "denied by egress policy: webhook needs an explicit IP allow entry (a private address, allow it with CIDRS = 10.0.0.5/32), deny 'example.com(10.0.0.5:80)': rule hosts on example.com(10.0.0.5:80): not covered: wrong resolve pin: resolved 10.0.0.5 is outside RESOLVE_CIDRS 10.50.0.0/16",
		},
		{
			name:   "unresolved name fails closed with a pin",
			policy: NewPolicy("webhook", Strict, WithAllowRules([]Rule{pinRule}, "")),
			host:   "example.com",
			want:   `denied by egress policy: webhook can only call allowed HTTP servers, deny 'example.com': rule hosts on example.com: not covered: wrong resolve pin: "example.com" did not resolve, RESOLVE_CIDRS 10.50.0.0/16 can not be checked`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var addr netip.Addr
			if tc.ip != "" {
				addr = netip.MustParseAddr(tc.ip)
			}
			err := tc.policy.checkAddr(tc.host, netip.AddrPortFrom(addr, 80))
			assert.EqualError(t, err, tc.want)
		})
	}
}

// the SSRF-critical invariant: a hostname-only allow entry never covers a
// non-public address, the resolved address needs IP-level coverage
func TestAllowNameOnlyNeverCoversRestricted(t *testing.T) {
	allow := NewPolicy("test", Lax, WithAllowRules(ruleList(t, "example.com"), "k"))
	assert.NoError(t, allow.checkAddr("example.com", netip.MustParseAddrPort("8.8.8.8:80")), "a public target is covered by name")
	err := allow.checkAddr("example.com", netip.MustParseAddrPort("10.0.0.5:80"))
	assert.ErrorIs(t, err, errNameOnly)
	assert.ErrorContains(t, err, "matched by name only")
	covered := NewPolicy("test", Lax, WithAllowRules(ruleList(t, "example.com, 10.0.0.0/8"), "k"))
	assert.NoError(t, covered.checkAddr("example.com", netip.MustParseAddrPort("10.0.0.5:80")), "a CIDRS entry covers the restricted address")
}

// a policy without list options behaves like one with empty lists
func TestPolicyWithoutLists(t *testing.T) {
	lax := NewPolicy("test", Lax)
	assert.NoError(t, lax.checkAddr("", netip.AddrPortFrom(netip.MustParseAddr("8.8.8.8"), 80))) // public targets pass
	assert.Error(t, lax.checkAddr("", netip.AddrPortFrom(netip.MustParseAddr("10.0.0.5"), 80)))  // restricted targets need an entry
	strict := NewPolicy("test", Strict)
	err := strict.checkAddr("", netip.AddrPortFrom(netip.MustParseAddr("8.8.8.8"), 80)) // strict denies without an entry
	assert.ErrorContains(t, err, "can only call allowed HTTP servers")
	assert.NotContains(t, err.Error(), "check your", "no key given, no setting hint rendered")
}

// a rule built programmatically with an empty (non-nil) Ports slice is
// portless and gets the mode default, it must not silently match no port
func TestEmptyPortsSliceIsPortless(t *testing.T) {
	allow := NewPolicy("t", Strict, WithAllowRules([]Rule{{Name: "r", Domains: []string{"example.com"}, Ports: []PortRange{}}}, "k"))
	assert.NoError(t, allow.checkAddr("example.com", netip.MustParseAddrPort("8.8.8.8:80"))) // strict default covers 80
	assert.Error(t, allow.checkAddr("example.com", netip.MustParseAddrPort("8.8.8.8:8080")))
	deny := NewPolicy("t", Lax, WithBlockRules([]Rule{{Name: "r", CIDRs: []netip.Prefix{netip.MustParsePrefix("8.8.0.0/16")}, Ports: []PortRange{}}}, "k"))
	assert.ErrorIs(t, deny.checkAddr("", netip.MustParseAddrPort("8.8.8.8:8080")), ErrDenied) // deny default covers every port
}

func TestParseMode(t *testing.T) {
	assert.Equal(t, Strict, ParseMode("strict"))
	assert.Equal(t, Lax, ParseMode(""))
	assert.Equal(t, Lax, ParseMode("lax"))
	assert.Equal(t, Lax, ParseMode("anything-else"), "anything but strict is lax")
}

// dialPort resolves the dial port: an explicit valid port wins, a zero port and
// a portless URL fall back to the scheme default
func TestDialPort(t *testing.T) {
	assert.Equal(t, uint16(80), dialPort(hostURL(t, "http://example.com/")))
	assert.Equal(t, uint16(443), dialPort(hostURL(t, "https://example.com/")))
	assert.Equal(t, uint16(9418), dialPort(hostURL(t, "git://example.com/")))
	assert.Equal(t, uint16(8080), dialPort(hostURL(t, "http://example.com:8080/")), "explicit port wins over the scheme default")
	assert.Equal(t, uint16(80), dialPort(&url.URL{Scheme: "http", Host: "example.com:0"}), "port zero is no port")
	assert.Equal(t, uint16(80), dialPort(&url.URL{Scheme: "http", Host: "example.com:abc"}), "an invalid port is no port")
}

// CheckHost pre-screens IP-literal targets and honors the URL's explicit port
// against the rules' PORTS
func TestCheckHostIPLiteralAndPort(t *testing.T) {
	lan443, err := NewRule(RuleSpec{Name: "lan", CIDRs: []string{"10.0.0.0/8"}, Ports: []string{"443"}})
	require.NoError(t, err)
	strict := NewPolicy("t", Strict, WithAllowRules([]Rule{lan443}, "k"))
	assert.NoError(t, strict.CheckHost(hostURL(t, "http://10.0.0.5:443/")), "explicit port overrides the http default 80")
	assert.ErrorIs(t, strict.CheckHost(hostURL(t, "http://10.0.0.5:80/")), ErrDenied, "the URL's port is checked against PORTS")
	assert.ErrorIs(t, strict.CheckHost(hostURL(t, "http://10.0.0.5/")), ErrDenied)
	assert.ErrorIs(t, strict.CheckHost(hostURL(t, "http://192.0.2.1/")), ErrDenied, "reserved is denied before the allow gate")

	lax := NewPolicy("t", Lax)
	assert.NoError(t, lax.CheckHost(hostURL(t, "http://8.8.8.8/")), "public literal passes in lax mode")
	assert.ErrorIs(t, lax.CheckHost(hostURL(t, "http://10.0.0.5/")), ErrDenied, "a restricted literal still needs an allow entry")

	host443, err := NewRule(RuleSpec{Name: "h", Domains: []string{"example.com"}, Ports: []string{"443"}})
	require.NoError(t, err)
	named := NewPolicy("t", Strict, WithAllowRules([]Rule{host443}, "k"))
	assert.NoError(t, named.CheckHost(hostURL(t, "https://example.com:443/")))
	assert.ErrorIs(t, named.CheckHost(hostURL(t, "https://example.com:8443/")), ErrDenied)
}

// an unresolved host name (invalid address) classifies as public: lax lets it
// through and the dial-time check re-classifies the resolved address
func TestClassifyAddr(t *testing.T) {
	assert.Equal(t, classPublic, classifyAddr(netip.Addr{}))
	assert.Equal(t, classRestricted, classifyAddr(netip.MustParseAddr("fe80::1")), "link-local stays allow-listable")
	assert.Equal(t, classPublic, classifyAddr(netip.MustParseAddr("2001:4860:4860::8888")))
	assert.Equal(t, classReserved, classifyAddr(netip.MustParseAddr("ff02::1")), "multicast floor")
	assert.Equal(t, classReserved, classifyAddr(netip.MustParseAddr("2001::1")), "Teredo floor")
	assert.Equal(t, classRestricted, classifyAddr(netip.MustParseAddr("192.88.99.1")), "the deprecated 6to4 anycast range is restricted")
}

// zones are stripped in checkAddr before classification — prefix floors and
// the NAT64 decode never match zoned addresses — and only zoned link-local
// stays hard-denied
func TestCheckAddrZone(t *testing.T) {
	lax := NewPolicy("test", Lax)
	denied := func(ip string) error { return lax.checkAddr("", netip.MustParseAddrPort(ip)) }
	assert.ErrorIs(t, denied("[fe80::1%eth0]:80"), ErrDenied, "zoned link-local is hard-denied")
	assert.ErrorContains(t, denied("[fe80::1%eth0]:80"), "reserved")
	assert.NoError(t, denied("[2001:4860:4860::8888%eth0]:80"), "zoned public passes in lax like unzoned")
	assert.ErrorIs(t, denied("[fc00::1%eth0]:80"), ErrDenied, "zoned ULA is restricted like unzoned")
	assert.ErrorIs(t, denied("[ff02::1%eth0]:80"), ErrDenied, "zoned multicast still hits the ff00::/8 floor")
	assert.ErrorIs(t, denied("[2001::1%eth0]:80"), ErrDenied, "zoned Teredo still hits the 2001::/32 floor")
	assert.ErrorIs(t, denied("[64:ff9b::7f00:1%eth0]:80"), ErrDenied, "zoned NAT64 decodes like unzoned: the embedded loopback is restricted, denied in lax")
	assert.ErrorIs(t, NewPolicy("test", Strict).checkAddr("", netip.MustParseAddrPort("[2001:4860:4860::8888%eth0]:80")), ErrDenied, "strict still requires an allow entry for zoned public")
}

func TestRestrictedHint(t *testing.T) {
	assert.Equal(t, "a loopback address, allow it with CIDRS = loopback", restrictedHint(netip.MustParseAddr("127.0.0.1")))
	assert.Equal(t, "a private address, allow it with CIDRS = 10.0.0.1/32", restrictedHint(netip.MustParseAddr("10.0.0.1")), "the hint suggests the host route, not the broad private alias")
	assert.Equal(t, "a CGNAT address, allow it with CIDRS = 100.64.0.1/32", restrictedHint(netip.MustParseAddr("100.64.0.1")))
	assert.Equal(t, "a link-local address, allow it with an explicit CIDR", restrictedHint(netip.MustParseAddr("169.254.1.1")))
	assert.Equal(t, "an IPv6 link-local address, always denied: dialing it needs a zone and zoned addresses are not allow-listable", restrictedHint(netip.MustParseAddr("fe80::1")))
	assert.Equal(t, "a restricted address, allow it with an explicit CIDR", restrictedHint(netip.MustParseAddr("192.0.0.192")))
}

func TestPortlessRulesGetModeDefaultPorts(t *testing.T) {
	allowRule, err := NewRule(RuleSpec{CIDRs: []string{"10.0.0.0/8"}})
	require.NoError(t, err)
	denyRule, err := NewRule(RuleSpec{CIDRs: []string{"8.8.8.8/32"}})
	require.NoError(t, err)

	strict := NewPolicy("test", Strict, WithAllowRules([]Rule{allowRule}, ""))
	assert.NoError(t, strict.CheckHost(hostURL(t, "http://10.0.0.5:80")))
	assert.NoError(t, strict.CheckHost(hostURL(t, "http://10.0.0.5:443")))
	assert.Error(t, strict.CheckHost(hostURL(t, "http://10.0.0.5:8080")), "a strict allow defaults to the web ports")

	lax := NewPolicy("test", Lax, WithAllowRules([]Rule{allowRule}, ""))
	assert.NoError(t, lax.CheckHost(hostURL(t, "http://10.0.0.5:8080")), "a lax allow defaults to every port")

	for _, mode := range []Mode{Lax, Strict} {
		p := NewPolicy("test", mode, WithBlockRules([]Rule{denyRule}, ""))
		assert.Error(t, p.CheckHost(hostURL(t, "http://8.8.8.8:12345")), "a deny defaults to every port in both modes")
	}
}

func TestDefaultPorts(t *testing.T) {
	all := []PortRange{{start: 0, end: 65535}}
	web := []PortRange{{start: 80, end: 80}, {start: 443, end: 443}}
	assert.Equal(t, all, DefaultPorts(Lax, true))
	assert.Equal(t, all, DefaultPorts(Lax, false), "lax-mode allow rules cover every port")
	assert.Equal(t, all, DefaultPorts(Strict, true))
	assert.Equal(t, web, DefaultPorts(Strict, false))
}

func TestNormalizeHost(t *testing.T) {
	assert.Equal(t, "example.com", normalizeHost(" Example.COM. "))
	assert.Equal(t, "example.com", normalizeHost("example.com:443"))
	assert.Equal(t, "10.0.0.5", normalizeHost("10.0.0.5"))
	assert.Equal(t, "example.com", normalizeHost("example.com.."), "trailing dots normalize like domain patterns do")
}

func TestDenialNamesSetting(t *testing.T) {
	err := NewPolicy("webhook", Strict, WithAllowRules(ruleList(t, "example.com"), "security.ALLOWED_HOST_LIST")).checkAddr("other.com", netip.AddrPortFrom(netip.MustParseAddr("8.8.8.8"), 80))
	assert.ErrorIs(t, err, ErrDenied)
	assert.ErrorContains(t, err, "webhook can only call allowed HTTP servers (check your security.ALLOWED_HOST_LIST setting), deny 'other.com(8.8.8.8:80)'")

	err = NewPolicy("webhook", Lax, WithBlockRules(ruleList(t, "evil.com"), "migrations.BLOCKED_HOST_LIST")).CheckHost(hostURL(t, "http://evil.com"))
	assert.ErrorIs(t, err, ErrDenied)
	assert.ErrorContains(t, err, "webhook can not call blocked HTTP servers (check your migrations.BLOCKED_HOST_LIST setting), deny 'evil.com', matched by rule \"test\"")
}

func hostURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u
}

func TestCheckHostIPs(t *testing.T) {
	ips := func(addrs ...string) (ret []net.IP) {
		for _, addr := range addrs {
			ret = append(ret, net.ParseIP(addr))
		}
		return ret
	}

	blocked := NewPolicy("test", Lax, WithAllowRules(ruleList(t, "private"), ""), WithBlockRules(ruleList(t, "blocked.example.com"), ""))
	assert.NoError(t, blocked.checkHostIPs(hostURL(t, "http://example.com"), ips("::1", "8.8.8.8"), false))
	assert.ErrorIs(t, blocked.checkHostIPs(hostURL(t, "http://example.com"), ips("8.8.8.8", "::1"), true), ErrDenied) // a proxy may pick any address
	assert.NoError(t, blocked.checkHostIPs(hostURL(t, "http://example.com"), ips("8.8.8.8", "10.0.0.5"), true))
	assert.NoError(t, blocked.checkHostIPs(hostURL(t, "http://example.com"), nil, false)) // unresolved name, the dialer re-checks the resolved address
	assert.Error(t, blocked.checkHostIPs(hostURL(t, "http://blocked.example.com"), ips("8.8.8.8"), false))
	assert.Error(t, blocked.checkHostIPs(hostURL(t, "http://blocked.example.com"), nil, false))

	// a hostname-only allow entry never covers a non-public address, the host
	// rule pins the resolved range with RESOLVE_CIDRS
	hostRule, err := NewRule(RuleSpec{Name: "hosts", Domains: []string{"*.example.com"}, ResolveCIDRs: []string{"192.168.0.0/16"}, Ports: []string{"*"}})
	require.NoError(t, err)
	allowed := NewPolicy("test", Strict, WithAllowRules(append(ruleList(t, "10.0.0.0/8"), hostRule), ""))
	assert.NoError(t, allowed.checkHostIPs(hostURL(t, "http://"), ips("10.0.0.5"), false))
	assert.NoError(t, allowed.checkHostIPs(hostURL(t, "http://git.example.com"), ips("192.168.0.1"), false))
	assert.Error(t, allowed.checkHostIPs(hostURL(t, "http://git.example.com"), nil, false)) // unresolved name fails closed with a RESOLVE_CIDRS pin
	assert.Error(t, allowed.checkHostIPs(hostURL(t, "http://other.com"), ips("192.168.0.1"), false))
	assert.Error(t, allowed.checkHostIPs(hostURL(t, "http://other.com"), nil, false))

	builtins := NewPolicy("test", Lax, WithAllowRules(ruleList(t, "private, loopback"), ""))
	for _, ip := range []string{"198.18.0.1", "2001:2::1", "::1"} {
		assert.NoError(t, builtins.checkHostIPs(hostURL(t, "http://example.com"), ips(ip), false), ip)
	}
	assert.NoError(t, builtins.checkHostIPs(hostURL(t, "http://example.com"), ips("100.100.100.200"), false))  // cloud metadata is opt-in with its containing range
	assert.NoError(t, builtins.checkHostIPs(hostURL(t, "http://example.com"), ips("64:ff9b::808:808"), false)) // NAT64 WKP decodes to the embedded public 8.8.8.8
	for _, ip := range []string{
		"0.1.2.3", "168.63.129.16", "169.254.169.254", "192.0.0.192", "192.88.99.1", "::7f00:1", "::ffff:0:a00:5",
		"64:ff9b::a9fe:a9fe", "2001::1", "2002::1", "fe80::1", "fec0::1",
	} {
		assert.Error(t, builtins.checkHostIPs(hostURL(t, "http://example.com"), ips(ip), false), ip)
	}
}

func TestPreresolveToggle(t *testing.T) {
	newPolicy := func(preresolve bool, lookups *int) *Policy {
		p := NewPolicy("test", Lax,
			WithBlockRules(ruleList(t, "evil.com, 10.0.0.0/8"), ""),
			WithPreresolve(preresolve))
		p.lookupIP = func(context.Context, string) ([]net.IP, error) {
			(*lookups)++
			return []net.IP{net.ParseIP("10.1.2.3")}, nil
		}
		return p
	}

	t.Run("on: the lookup runs and CIDRS denies apply to hostnames", func(t *testing.T) {
		var lookups int
		p := newPolicy(true, &lookups)
		assert.ErrorIs(t, p.CheckHostIPs(t.Context(), hostURL(t, "http://example.com")), ErrDenied, "example.com resolves into the denied 10.0.0.0/8")
		assert.Equal(t, 1, lookups)
	})

	t.Run("off: no lookup, hostnames are screened by name only", func(t *testing.T) {
		var lookups int
		p := newPolicy(false, &lookups)
		assert.NoError(t, p.CheckHostIPs(t.Context(), hostURL(t, "http://example.com")), "the CIDRS deny can not apply without a resolution")
		assert.Equal(t, 0, lookups)
		assert.ErrorIs(t, p.CheckHostIPs(t.Context(), hostURL(t, "http://evil.com")), ErrDenied, "the DOMAINS deny still applies by name")
		assert.Equal(t, 0, lookups)
	})
}

func TestNewDialContext(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	addr := ln.Addr().String()

	p := NewPolicy("test", Lax, WithBlockRules(ruleList(t, "loopback"), ""))
	// a direct dial is checked at connect time: loopback is block-listed
	_, err = p.NewDialContext()(t.Context(), "tcp", addr)
	assert.ErrorIs(t, err, ErrDenied)
	// the request-scoped annotation exempts exactly that request's proxy dial
	ctx := context.WithValue(t.Context(), proxyContextKey{}, proxySelection{addr: addr})
	conn, err := p.dialContext(ctx, "tcp", addr)
	require.NoError(t, err)
	_ = conn.Close()
	// another request without the annotation dialing the same address is still checked
	_, err = p.dialContext(t.Context(), "tcp", addr)
	assert.ErrorIs(t, err, ErrDenied)
	// an annotation for a different address does not exempt this dial
	ctxOther := context.WithValue(t.Context(), proxyContextKey{}, proxySelection{addr: "127.0.0.1:1"})
	_, err = p.dialContext(ctxOther, "tcp", addr)
	assert.ErrorIs(t, err, ErrDenied)
	// Windows dials wildcard addresses as loopback, so Control never sees them: pre-checked before dialing
	_, port, _ := net.SplitHostPort(addr)
	_, err = NewPolicy("test", Lax, WithAllowRules(ruleList(t, "loopback"), "")).NewDialContext()(t.Context(), "tcp", net.JoinHostPort("0.0.0.0", port))
	assert.ErrorIs(t, err, ErrDenied)
}

func TestProxy(t *testing.T) {
	for raw, want := range map[string]string{
		"http://127.0.0.1":        "127.0.0.1:80",
		"socks5://[::1]":          "[::1]:1080",
		"https://proxy.corp:8443": "proxy.corp:8443",
	} {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		assert.Equal(t, want, ProxyDialAddr(u), raw)
	}

	_, err := NewPolicy("test", Lax, WithProxy(http.ProxyURL(&url.URL{Scheme: "socks4", Host: "proxy.corp:1080"}))).Proxy(&http.Request{})
	assert.ErrorContains(t, err, "unsupported proxy scheme")
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func okResponse(req *http.Request) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader("ok")),
		Request:    req,
	}
}

// newTestTransport returns the enforcing wrapper with its hand-off swappable
func newTestTransport(t *testing.T, p *Policy) *transport {
	t.Helper()
	tr, ok := p.WrapTransport(DefaultHTTPTransport()).(*transport)
	require.True(t, ok, "WrapTransport returns the unexported wrapper")
	return tr
}

// expectDenied round-trips req, asserts the policy denied it and closes any response
func expectDenied(t *testing.T, tr http.RoundTripper, req *http.Request) {
	t.Helper()
	resp, err := tr.RoundTrip(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	assert.ErrorIs(t, err, ErrDenied)
}

func TestTransportRoundTrip(t *testing.T) {
	proxyURL := &url.URL{Scheme: "http", Host: "proxy.corp:8080"}
	fixedProxy := func(*http.Request) (*url.URL, error) { return proxyURL, nil }
	noProxy := func(*http.Request) (*url.URL, error) { return nil, nil } //nolint:nilnil // a nil URL selects a direct connection, per the http.Transport.Proxy contract
	publicIPs := func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("93.184.216.34")}, nil }
	noDNS := func(context.Context, string) ([]net.IP, error) { return nil, errors.New("no resolver") }
	get := func(host string) *http.Request {
		return &http.Request{Method: http.MethodGet, URL: &url.URL{Scheme: "http", Host: host}}
	}

	t.Run("proxied target is prechecked and the selection is annotated", func(t *testing.T) {
		p := NewPolicy("test", Lax, WithProxy(fixedProxy))
		p.lookupIP = publicIPs
		var got *http.Request
		tr := newTestTransport(t, p)
		tr.next = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			got = req
			return okResponse(req), nil
		})
		resp, err := tr.RoundTrip(get("example.com"))
		require.NoError(t, err)
		_ = resp.Body.Close()
		require.NotNil(t, got)
		sel, ok := got.Context().Value(proxyContextKey{}).(proxySelection)
		require.True(t, ok, "the wrapper annotates the request with the selected proxy")
		assert.Equal(t, proxyURL, sel.url)
		assert.Equal(t, "proxy.corp:8080", sel.addr)
	})

	t.Run("proxied target denied by name never reaches the transport", func(t *testing.T) {
		p := NewPolicy("test", Lax, WithBlockRules(ruleList(t, "evil.com"), ""), WithProxy(fixedProxy))
		p.lookupIP = publicIPs
		called := false
		tr := newTestTransport(t, p)
		tr.next = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			called = true
			return okResponse(req), nil
		})
		expectDenied(t, tr, get("evil.com"))
		assert.False(t, called, "the precheck denies before the hand-off")
	})

	t.Run("proxied internal IP literal is denied in lax without any resolver", func(t *testing.T) {
		p := NewPolicy("test", Lax, WithProxy(fixedProxy))
		p.lookupIP = noDNS // IP literals need no resolver: CheckHost parses them
		tr := newTestTransport(t, p)
		tr.next = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return nil, errors.New("must not be reached")
		})
		expectDenied(t, tr, get("10.0.0.5"))
	})

	t.Run("direct requests are not prechecked", func(t *testing.T) {
		p := NewPolicy("test", Lax, WithBlockRules(ruleList(t, "evil.com"), ""), WithProxy(noProxy))
		p.lookupIP = noDNS
		called := false
		tr := newTestTransport(t, p)
		tr.next = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			called = true
			return okResponse(req), nil
		})
		resp, err := tr.RoundTrip(get("evil.com"))
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.True(t, called, "direct requests rely on the connect-time check, not a precheck")
	})

	t.Run("unresolvable proxied name falls back to the name-only screen", func(t *testing.T) {
		// lax: an unlisted unresolvable name passes as public
		p := NewPolicy("test", Lax, WithProxy(fixedProxy))
		p.lookupIP = noDNS
		tr := newTestTransport(t, p)
		called := false
		tr.next = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			called = true
			return okResponse(req), nil
		})
		resp, err := tr.RoundTrip(get("unresolvable.invalid"))
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.True(t, called)

		// a deny entry still applies by name
		p2 := NewPolicy("test", Lax, WithBlockRules(ruleList(t, "unresolvable.invalid"), ""), WithProxy(fixedProxy))
		p2.lookupIP = noDNS
		tr2 := newTestTransport(t, p2)
		tr2.next = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return nil, errors.New("must not be reached")
		})
		expectDenied(t, tr2, get("unresolvable.invalid"))

		// strict requires an allow entry even for the name-only screen
		p3 := NewPolicy("test", Strict, WithProxy(fixedProxy))
		p3.lookupIP = noDNS
		tr3 := newTestTransport(t, p3)
		tr3.next = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return nil, errors.New("must not be reached")
		})
		expectDenied(t, tr3, get("unresolvable.invalid"))

		// and passes with a matching allow entry
		p4 := NewPolicy("test", Strict, WithAllowRules(ruleList(t, "unresolvable.invalid"), ""), WithProxy(fixedProxy))
		p4.lookupIP = noDNS
		tr4 := newTestTransport(t, p4)
		called4 := false
		tr4.next = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			called4 = true
			return okResponse(req), nil
		})
		resp4, err := tr4.RoundTrip(get("unresolvable.invalid"))
		require.NoError(t, err)
		_ = resp4.Body.Close()
		assert.True(t, called4)
	})
}

func TestTransportRedirectHopPrechecked(t *testing.T) {
	proxyURL := &url.URL{Scheme: "http", Host: "proxy.corp:8080"}
	p := NewPolicy("test", Lax, WithBlockRules(ruleList(t, "evil.com"), ""), WithProxy(func(*http.Request) (*url.URL, error) { return proxyURL, nil }))
	p.lookupIP = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("93.184.216.34")}, nil }
	calls := 0
	tr := newTestTransport(t, p)
	tr.next = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": []string{"http://evil.com/hook"}},
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    req,
		}, nil
	})
	client := &http.Client{Transport: tr}
	resp, err := client.Get("http://example.com/start")
	if resp != nil {
		_ = resp.Body.Close()
	}
	assert.ErrorIs(t, err, ErrDenied, "the redirect hop is prechecked like the first request")
	assert.Equal(t, 1, calls, "the denied hop never reaches the transport")
}

func TestTransportProxyDialExemption(t *testing.T) {
	// the operator's proxy lives on a block-listed loopback address: only the
	// selecting request's dial to it is exempt from the lists
	operator := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("proxied:" + r.URL.String()))
	}))
	defer operator.Close()
	opURL, err := url.Parse(operator.URL)
	require.NoError(t, err)

	p := NewPolicy("test", Lax,
		WithBlockRules(ruleList(t, "loopback"), ""),
		WithProxy(func(*http.Request) (*url.URL, error) { return opURL, nil }))
	p.lookupIP = func(context.Context, string) ([]net.IP, error) { return nil, errors.New("no resolver") } // IP literals need no resolver
	tr := newTestTransport(t, p)

	// a public IP-literal target passes the precheck and rides the exempted proxy dial
	req, err := http.NewRequest(http.MethodGet, "http://93.184.216.34/", nil)
	require.NoError(t, err)
	resp, err := tr.RoundTrip(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, "proxied:http://93.184.216.34/", string(body))

	// a block-listed target is denied by the precheck before any dial
	req2, err := http.NewRequest(http.MethodGet, "http://127.0.0.1/", nil)
	require.NoError(t, err)
	expectDenied(t, tr, req2)
}

func TestCheckHostSpellings(t *testing.T) {
	p := NewPolicy("test", Lax, WithBlockRules(ruleList(t, "blocked.example"), ""))
	p.lookupIP = func(context.Context, string) ([]net.IP, error) { return nil, errors.New("no resolver") }
	for _, host := range []string{
		"ｂlocked.example", "①⑥⑨.②⑤④.①⑥⑨.②⑤④", "１２７.0.0.1", // net/http maps these to ASCII for the proxy
		"127.1", "2130706433", "0x7f000001", "127.0.0.1.", // resolvers accept these as IPv4 addresses
	} {
		assert.ErrorIs(t, p.CheckHostIPs(t.Context(), &url.URL{Scheme: "https", Host: host}), ErrDenied, host)
	}
	for _, host := range []string{"münchen.example", "under_score.example", "8.8.8.8", "1.example", "0xabc.example"} {
		assert.NoError(t, p.CheckHostIPs(t.Context(), &url.URL{Scheme: "https", Host: host}), host)
	}
}

func TestDenyEmbeddedIPv4(t *testing.T) {
	for _, tc := range []struct {
		deny, target string
		denied       bool
	}{
		{"64:ff9b::808:808/128", "64:ff9b::808:808", true},
		{"64:ff9b::808:808/128", "8.8.8.8", true},
		{"::ffff:8.8.8.0/120", "8.8.8.8", true},
		{"64:ff9b::/96", "64:ff9b::808:808", true},
		{"64:ff9b::/96", "8.8.8.8", false},
	} {
		rule, err := NewRule(RuleSpec{CIDRs: []string{tc.deny}})
		require.NoError(t, err)
		err = NewPolicy("test", Lax, WithBlockRules([]Rule{rule}, "")).checkAddr("", netip.AddrPortFrom(netip.MustParseAddr(tc.target), 80))
		assert.Equal(t, tc.denied, err != nil, "%+v", tc)
	}
}

type closeRecorder struct {
	io.Reader
	closed bool
}

func (c *closeRecorder) Close() error {
	c.closed = true
	return nil
}

func TestTransportClosesBodyOnDenial(t *testing.T) {
	proxyURL := &url.URL{Scheme: "http", Host: "proxy.corp:8080"}
	for _, proxyErr := range []error{nil, errors.New("no proxy")} {
		p := NewPolicy("test", Lax, WithProxy(func(*http.Request) (*url.URL, error) { return proxyURL, proxyErr }))
		body := &closeRecorder{Reader: strings.NewReader("x")}
		req, err := http.NewRequest(http.MethodPost, "http://10.0.0.5", body)
		require.NoError(t, err)
		_, err = p.WrapTransport(DefaultHTTPTransport()).RoundTrip(req) //nolint:bodyclose // always fails
		require.Error(t, err)
		assert.True(t, body.closed)
	}
}

func TestCheckHostIPsLookupTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := NewPolicy("test", Lax)
		p.lookupIP = func(ctx context.Context, _ string) ([]net.IP, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		start := time.Now()
		assert.NoError(t, p.CheckHostIPs(t.Context(), hostURL(t, "http://example.com")))
		assert.Equal(t, lookupTimeout, time.Since(start))
	})
}
