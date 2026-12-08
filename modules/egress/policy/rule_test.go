// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package policy

import (
	"errors"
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
		assert.NoError(t, rule.check("example.com", netip.MustParseAddrPort("93.184.216.34:80")))
		assert.NoError(t, rule.check("sub.partner.com", netip.MustParseAddrPort("93.184.216.34:443")))
		assert.Error(t, rule.check("example.com", netip.MustParseAddrPort("93.184.216.34:8080")), "port not covered")
		assert.Error(t, rule.check("other.com", netip.MustParseAddrPort("93.184.216.34:80")))
		assert.Error(t, rule.check("partner.com", netip.MustParseAddrPort("93.184.216.34:80")), "wildcard never matches the apex")
	})

	t.Run("cidr match", func(t *testing.T) {
		rule, err := NewRule(RuleSpec{CIDRs: []string{"10.0.0.0/8", "169.254.169.254/32"}, Ports: []string{"*"}})
		require.NoError(t, err)
		assert.NoError(t, rule.check("", netip.MustParseAddrPort("10.1.2.3:8080")))
		assert.NoError(t, rule.check("any.host.name", netip.MustParseAddrPort("169.254.169.254:12345")))
		assert.Error(t, rule.check("", netip.MustParseAddrPort("11.0.0.1:80")))
	})

	t.Run("domains and cidrs are OR-ed", func(t *testing.T) {
		// a domain hit covers the target even when the resolved IP is outside every CIDRS
		rule, err := NewRule(RuleSpec{Domains: []string{"example.com"}, CIDRs: []string{"10.0.0.0/8"}, Ports: []string{"*"}})
		require.NoError(t, err)
		assert.NoError(t, rule.check("example.com", netip.MustParseAddrPort("8.8.8.8:80")))
		assert.NoError(t, rule.check("", netip.MustParseAddrPort("10.1.2.3:80")))
		assert.Error(t, rule.check("other.com", netip.MustParseAddrPort("8.8.8.8:80")))
	})

	t.Run("empty rule matches nothing", func(t *testing.T) {
		_, err := NewRule(RuleSpec{Ports: []string{"*"}})
		require.Error(t, err)
	})

	t.Run("resolve pin on domains only", func(t *testing.T) {
		rule, err := NewRule(RuleSpec{Domains: []string{"example.com"}, CIDRs: []string{"10.0.0.0/8"}, ResolveCIDRs: []string{"10.50.0.0/16"}, Ports: []string{"*"}})
		require.NoError(t, err)
		assert.NoError(t, rule.check("example.com", netip.MustParseAddrPort("10.50.1.2:8080")), "resolved inside the pin")
		assert.Error(t, rule.check("example.com", netip.MustParseAddrPort("8.8.8.8:80")), "resolved outside the pin")
		assert.Error(t, rule.check("example.com", netip.AddrPort{}), "unresolved name fails closed")
		assert.NoError(t, rule.check("", netip.MustParseAddrPort("10.9.9.9:80")), "a CIDRS match is not pinned")
	})
}

func TestMissSentinels(t *testing.T) {
	portRule, err := NewRule(RuleSpec{CIDRs: []string{"10.0.0.0/8"}, Ports: []string{"80"}})
	require.NoError(t, err)
	pinRule, err := NewRule(RuleSpec{Domains: []string{"example.com"}, ResolveCIDRs: []string{"10.50.0.0/16"}, Ports: []string{"*"}})
	require.NoError(t, err)

	portMiss := portRule.check("", netip.MustParseAddrPort("10.1.2.3:8080"))
	assert.ErrorIs(t, portMiss, errMissPort)
	assert.ErrorIs(t, portMiss, errMiss, "every leaf sentinel wraps the general miss")
	assert.NotErrorIs(t, portMiss, errMissPin)

	pinMiss := pinRule.check("example.com", netip.MustParseAddrPort("8.8.8.8:80"))
	assert.ErrorIs(t, pinMiss, errMissPin)
	assert.ErrorIs(t, pinMiss, errMiss)

	noneMiss := portRule.check("", netip.MustParseAddrPort("11.0.0.1:80"))
	assert.ErrorIs(t, noneMiss, errMissNone)
	assert.NotErrorIs(t, noneMiss, errMissPort)

	assert.NoError(t, portRule.check("", netip.MustParseAddrPort("10.1.2.3:80")), "hit is nil, not an error")

	// mostSpecificMiss picks by missPriority order, not by wrap order
	joined := errors.Join(noneMiss, portMiss)
	assert.ErrorIs(t, mostSpecificMiss(joined), errMissPort)
}

// rules use the RFC 9525-style matcher: a bare pattern is exact-only,
// "*." covers exactly one subdomain label, "**." any depth, wildcards never
// match the apex; the legacy host lists use the NO_PROXY-style matcher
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
