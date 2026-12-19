// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package policy

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// NewRule parses one RuleSpec, the raw key values of one
// [egress.allow.<name>]/[egress.deny.<name>] section
func TestNewRule(t *testing.T) {
	t.Run("domains only", func(t *testing.T) {
		rule, err := NewRule(RuleSpec{Name: "egress.allow.a", Domains: []string{" Example.COM ", "*.partner.com "}})
		require.NoError(t, err)
		assert.Equal(t, "egress.allow.a", rule.Name)
		assert.Equal(t, []string{"example.com", "*.partner.com"}, rule.Domains)
		assert.Empty(t, rule.CIDRs)
		assert.Empty(t, rule.ResolveCIDRs)
		assert.Empty(t, rule.Ports, "portless rule: the caller fills the default ports")
	})

	t.Run("trailing dots normalize", func(t *testing.T) {
		rule, err := NewRule(RuleSpec{Domains: []string{"example.com.."}})
		require.NoError(t, err)
		assert.Equal(t, []string{"example.com"}, rule.Domains)
	})

	t.Run("cidrs and named range", func(t *testing.T) {
		rule, err := NewRule(RuleSpec{CIDRs: []string{"10.0.0.0/8", "loopback"}})
		require.NoError(t, err)
		assert.Equal(t, []netip.Prefix{
			netip.MustParsePrefix("10.0.0.0/8"),
			netip.MustParsePrefix("127.0.0.0/8"),
			netip.MustParsePrefix("::1/128"),
		}, rule.CIDRs)
	})

	t.Run("ports", func(t *testing.T) {
		rule, err := NewRule(RuleSpec{Domains: []string{"a.com"}, Ports: []string{"80", "443"}})
		require.NoError(t, err)
		assert.Equal(t, []PortRange{{start: 80, end: 80}, {start: 443, end: 443}}, rule.Ports)

		rule, err = NewRule(RuleSpec{Domains: []string{"a.com"}, Ports: []string{"8080-8090"}})
		require.NoError(t, err)
		assert.Equal(t, []PortRange{{start: 8080, end: 8090}}, rule.Ports)

		rule, err = NewRule(RuleSpec{Domains: []string{"a.com"}, Ports: []string{"*"}})
		require.NoError(t, err)
		assert.Equal(t, []PortRange{{start: 0, end: 65535}}, rule.Ports)
	})

	t.Run("resolve cidrs", func(t *testing.T) {
		rule, err := NewRule(RuleSpec{Domains: []string{"a.com"}, ResolveCIDRs: []string{"10.50.0.0/16"}})
		require.NoError(t, err)
		assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("10.50.0.0/16")}, rule.ResolveCIDRs)
	})

	t.Run("private alias expands", func(t *testing.T) {
		rule, err := NewRule(RuleSpec{CIDRs: []string{"private"}})
		require.NoError(t, err)
		assert.Equal(t, []netip.Prefix{
			netip.MustParsePrefix("10.0.0.0/8"),
			netip.MustParsePrefix("172.16.0.0/12"),
			netip.MustParsePrefix("192.168.0.0/16"),
			netip.MustParsePrefix("fc00::/7"),
			netip.MustParsePrefix("100.64.0.0/10"),
		}, rule.CIDRs)
	})

	t.Run("port bounds", func(t *testing.T) {
		rule, err := NewRule(RuleSpec{Domains: []string{"a.com"}, Ports: []string{"65535", "80-80"}})
		require.NoError(t, err)
		assert.Equal(t, []PortRange{{start: 65535, end: 65535}, {start: 80, end: 80}}, rule.Ports)
	})

	t.Run("errors", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			spec RuleSpec
		}{
			{name: "no target", spec: RuleSpec{Ports: []string{"80"}}},
			{name: "only blank entries", spec: RuleSpec{Domains: []string{"", "  "}}},
			{name: "hostname in cidrs", spec: RuleSpec{CIDRs: []string{"example.com"}}},
			{name: "catch-all domain", spec: RuleSpec{Domains: []string{"*"}}},
			{name: "domain with port", spec: RuleSpec{Domains: []string{"example.com:80"}}},
			{name: "domain with slash", spec: RuleSpec{Domains: []string{"example.com/24"}}},
			{name: "IP literal domain", spec: RuleSpec{Domains: []string{"8.8.8.8"}}},
			{name: "wildcard mid-domain", spec: RuleSpec{Domains: []string{"ex*ample.com"}}},
			{name: "wildcard without dot", spec: RuleSpec{Domains: []string{"*example.com"}}},
			{name: "wildcard after prefix", spec: RuleSpec{Domains: []string{"*.ex*ample.com"}}},
			{name: "wildcard after double prefix", spec: RuleSpec{Domains: []string{"**.ex*ample.com"}}},
			{name: "second wildcard label", spec: RuleSpec{Domains: []string{"*.*.com"}}},
			{name: "empty label after wildcard", spec: RuleSpec{Domains: []string{"*..com"}}},
			{name: "empty label", spec: RuleSpec{Domains: []string{"example..com"}}},
			{name: "leading-dot domain", spec: RuleSpec{Domains: []string{".example.com"}}},
			{name: "glob metacharacter in domain", spec: RuleSpec{Domains: []string{"exa?mple.com"}}},
			{name: "character class in domain", spec: RuleSpec{Domains: []string{"exa[m]ple.com"}}},
			{name: "backslash in domain", spec: RuleSpec{Domains: []string{`exa\mple.com`}}},
			{name: "space in domain", spec: RuleSpec{Domains: []string{"exa mple.com"}}},
			{name: "non-ASCII domain", spec: RuleSpec{Domains: []string{"münich.com"}}},
			{name: "catch-all cidr", spec: RuleSpec{CIDRs: []string{"0.0.0.0/0"}}},
			{name: "bad port", spec: RuleSpec{Domains: []string{"a.com"}, Ports: []string{"99999"}}},
			{name: "port zero", spec: RuleSpec{Domains: []string{"a.com"}, Ports: []string{"0"}}},
			{name: "port too large", spec: RuleSpec{Domains: []string{"a.com"}, Ports: []string{"65536"}}},
			{name: "reversed range", spec: RuleSpec{Domains: []string{"a.com"}, Ports: []string{"90-80"}}},
			{name: "cidr with host bits", spec: RuleSpec{CIDRs: []string{"10.1.2.3/8"}}},
			{name: "cidr with zone", spec: RuleSpec{CIDRs: []string{"fe80::1%eth0/64"}}},
			{name: "resolve without domains", spec: RuleSpec{ResolveCIDRs: []string{"10.0.0.0/8"}, CIDRs: []string{"10.1.0.0/16"}}},
			{name: "bad resolve cidr", spec: RuleSpec{Domains: []string{"a.com"}, ResolveCIDRs: []string{"not-a-cidr"}}},
		} {
			_, err := NewRule(tc.spec)
			assert.Errorf(t, err, "case %q", tc.name)
		}
	})
}

func TestRuleCheck(t *testing.T) {
	t.Run("domain match", func(t *testing.T) {
		rule, err := NewRule(RuleSpec{Domains: []string{"example.com", "*.partner.com"}, Ports: []string{"80", "443"}})
		require.NoError(t, err)
		// no RESOLVE_CIDRS: a name hit is errNameOnly, not a full cover
		assert.ErrorIs(t, rule.CheckDomain("example.com", netip.MustParseAddrPort("93.184.216.34:80")), errNameOnly)
		assert.ErrorIs(t, rule.CheckDomain("sub.partner.com", netip.MustParseAddrPort("93.184.216.34:443")), errNameOnly)
		assert.ErrorIs(t, rule.CheckDomain("example.com", netip.MustParseAddrPort("93.184.216.34:8080")), errMissPort, "port not covered")
		assert.ErrorIs(t, rule.CheckDomain("other.com", netip.MustParseAddrPort("93.184.216.34:80")), errMissNone)
		assert.ErrorIs(t, rule.CheckDomain("partner.com", netip.MustParseAddrPort("93.184.216.34:80")), errMissNone, "wildcard never matches the apex")
		assert.ErrorIs(t, rule.CheckIP(netip.MustParseAddrPort("93.184.216.34:80")), errNoEntries, "no CIDRS branch")
	})

	t.Run("cidr match", func(t *testing.T) {
		rule, err := NewRule(RuleSpec{CIDRs: []string{"10.0.0.0/8", "169.254.169.254/32"}, Ports: []string{"*"}})
		require.NoError(t, err)
		assert.NoError(t, rule.CheckIP(netip.MustParseAddrPort("10.1.2.3:8080")))
		assert.NoError(t, rule.CheckIP(netip.MustParseAddrPort("169.254.169.254:12345")))
		assert.ErrorIs(t, rule.CheckIP(netip.MustParseAddrPort("11.0.0.1:80")), errMissNone)
		assert.ErrorIs(t, rule.CheckDomain("any.host.name", netip.MustParseAddrPort("10.1.2.3:8080")), errNoEntries, "no DOMAINS branch")
	})

	t.Run("portless rule covers every port", func(t *testing.T) {
		// NewRule leaves Ports nil and the layers above fill the mode default;
		// a programmatically built rule must not fail the port check on nil
		rule, err := NewRule(RuleSpec{CIDRs: []string{"10.0.0.0/8"}})
		require.NoError(t, err)
		assert.Empty(t, rule.Ports)
		assert.NoError(t, rule.CheckIP(netip.MustParseAddrPort("10.1.2.3:8080")))

		rule, err = NewRule(RuleSpec{Domains: []string{"example.com"}})
		require.NoError(t, err)
		assert.ErrorIs(t, rule.CheckDomain("example.com", netip.MustParseAddrPort("93.184.216.34:8080")), errNameOnly, "the port check passes, the miss is the missing pin")
	})

	t.Run("empty rule matches nothing", func(t *testing.T) {
		_, err := NewRule(RuleSpec{Ports: []string{"*"}})
		require.Error(t, err)
	})

	t.Run("resolve pin on domains only", func(t *testing.T) {
		rule, err := NewRule(RuleSpec{Domains: []string{"example.com"}, CIDRs: []string{"10.0.0.0/8"}, ResolveCIDRs: []string{"10.50.0.0/16"}, Ports: []string{"*"}})
		require.NoError(t, err)
		assert.NoError(t, rule.CheckDomain("example.com", netip.MustParseAddrPort("10.50.1.2:8080")), "resolved inside the pin")
		assert.ErrorIs(t, rule.CheckDomain("example.com", netip.MustParseAddrPort("8.8.8.8:80")), errMissPin, "resolved outside the pin")
		assert.ErrorIs(t, rule.CheckDomain("example.com", netip.AddrPort{}), errMissPin, "unresolved name fails closed")
		assert.NoError(t, rule.CheckIP(netip.MustParseAddrPort("10.9.9.9:80")), "a CIDRS match is not pinned")
	})
}

// String renders the rule in config syntax, the vocabulary denial and warning
// messages quote back
func TestRuleString(t *testing.T) {
	rule, err := NewRule(RuleSpec{Name: "r", Domains: []string{"a.com", "*.b.com"}, ResolveCIDRs: []string{"10.0.0.0/8"}, Ports: []string{"80", "443-445"}})
	require.NoError(t, err)
	assert.Equal(t, "DOMAINS=a.com,*.b.com RESOLVE_CIDRS=10.0.0.0/8 PORTS=80,443-445", rule.String())

	rule, err = NewRule(RuleSpec{Name: "r", CIDRs: []string{"10.0.0.0/8"}, Ports: []string{"*"}})
	require.NoError(t, err)
	assert.Equal(t, "CIDRS=10.0.0.0/8 PORTS=*", rule.String())

	rule, err = NewRule(RuleSpec{Name: "r", Domains: []string{"a.com"}})
	require.NoError(t, err)
	assert.Equal(t, "DOMAINS=a.com", rule.String(), "a portless rule renders without PORTS")
}

func TestAllReserved(t *testing.T) {
	assert.False(t, AllReserved(nil))
	assert.True(t, AllReserved([]netip.Prefix{netip.MustParsePrefix("168.63.129.16/32")}))
	assert.True(t, AllReserved([]netip.Prefix{netip.MustParsePrefix("168.63.129.16/32"), netip.MustParsePrefix("240.0.0.0/4")}))
	assert.False(t, AllReserved([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}), "private is restricted, not reserved")
	assert.False(t, AllReserved([]netip.Prefix{netip.MustParsePrefix("192.88.99.0/24")}), "the deprecated 6to4 anycast range is restricted since it moved out of the floor")
	assert.False(t, AllReserved([]netip.Prefix{netip.MustParsePrefix("168.63.129.16/32"), netip.MustParsePrefix("10.0.0.0/8")}), "one prefix outside the floor")
}

func TestMissSentinels(t *testing.T) {
	portRule, err := NewRule(RuleSpec{CIDRs: []string{"10.0.0.0/8"}, Ports: []string{"80"}})
	require.NoError(t, err)
	pinRule, err := NewRule(RuleSpec{Domains: []string{"example.com"}, ResolveCIDRs: []string{"10.50.0.0/16"}, Ports: []string{"*"}})
	require.NoError(t, err)

	portMiss := portRule.CheckIP(netip.MustParseAddrPort("10.1.2.3:8080"))
	assert.ErrorIs(t, portMiss, errMissPort)
	assert.ErrorIs(t, portMiss, errMiss, "every leaf sentinel wraps the general miss")
	assert.NotErrorIs(t, portMiss, errMissPin)

	pinMiss := pinRule.CheckDomain("example.com", netip.MustParseAddrPort("8.8.8.8:80"))
	assert.ErrorIs(t, pinMiss, errMissPin)
	assert.ErrorIs(t, pinMiss, errMiss)

	nameRule, err := NewRule(RuleSpec{Domains: []string{"example.com"}, Ports: []string{"80"}})
	require.NoError(t, err)
	nameMiss := nameRule.CheckDomain("example.com", netip.MustParseAddrPort("8.8.8.8:80"))
	assert.ErrorIs(t, nameMiss, errNameOnly)
	assert.ErrorIs(t, nameMiss, errMiss)

	noneMiss := portRule.CheckIP(netip.MustParseAddrPort("11.0.0.1:80"))
	assert.ErrorIs(t, noneMiss, errMissNone)
	assert.NotErrorIs(t, noneMiss, errMissPort)

	assert.NoError(t, portRule.CheckIP(netip.MustParseAddrPort("10.1.2.3:80")), "hit is nil, not an error")
}

// rules use the RFC 9525-style matcher: a bare pattern is exact-only,
// "*." covers exactly one subdomain label, "**." any depth, wildcards never
// match the apex; legacy leading-dot entries are normalized to "**." at parse
func TestMatchDomain(t *testing.T) {
	for _, tc := range []struct {
		pattern, host string
		want          bool
	}{
		{pattern: "example.com", host: "example.com", want: true},
		{pattern: "example.com", host: "sub.example.com"}, // a bare pattern is exact-only
		{pattern: "*.example.com", host: "sub.example.com", want: true},
		{pattern: "*.example.com", host: "a.b.example.com"}, // one label only
		{pattern: "*.example.com", host: "example.com"},     // apex never matches a wildcard
		{pattern: "*.example.com", host: "notexample.com"},  // dot-anchored
		{pattern: "**.example.com", host: "a.b.example.com", want: true},
		{pattern: "**.example.com", host: "sub.example.com", want: true},
		{pattern: "**.example.com", host: "example.com"}, // apex never matches
		{pattern: "sub.example.com", host: "sub.example.com", want: true},
		{pattern: "sub.example.com", host: "other.example.com"},
	} {
		assert.Equalf(t, tc.want, matchDomain(tc.host, tc.pattern), "pattern %q host %q", tc.pattern, tc.host)
	}
}
