// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"net/netip"
	"strings"
	"testing"

	"gitea.dev/modules/egress/policy"
	"gitea.dev/modules/log"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func portsContain(ports []policy.PortRange, port uint16) bool {
	for i := range ports {
		if ports[i].Contains(port) {
			return true
		}
	}
	return false
}

// ruleSections collects the named sections from cfg, in the given order
func ruleSections(t *testing.T, cfg ConfigProvider, names ...string) []ConfigSection {
	t.Helper()
	secs := make([]ConfigSection, 0, len(names))
	for _, name := range names {
		sec, err := cfg.GetSection(name)
		require.NoError(t, err, "section %s", name)
		secs = append(secs, sec)
	}
	return secs
}

func TestLoadRulesEmpty(t *testing.T) {
	rules := loadRules(nil, false)
	assert.NotNil(t, rules)
	assert.Empty(t, rules)
}

func TestLoadRulesDomains(t *testing.T) {
	cfg, err := NewConfigProviderFromData(`
[egress.allow.partners]
DOMAINS = *.partner.com, oauth.provider.com
`)
	require.NoError(t, err)

	rules := loadRules(ruleSections(t, cfg, "egress.allow.partners"), false)
	require.Len(t, rules, 1)
	assert.Equal(t, "partners", rules[0].Name, "the rule name is the <name> part of [egress.allow.partners]")
	assert.Equal(t, []string{"*.partner.com", "oauth.provider.com"}, rules[0].Domains)
	assert.Empty(t, rules[0].CIDRs)
	assert.Empty(t, rules[0].ResolveCIDRs)
}

func TestLoadRulesAllKeys(t *testing.T) {
	defer test.MockVariableValue(&StartupProblems, nil)()
	cfg, err := NewConfigProviderFromData(`
[egress.deny.metadata]
DOMAINS = metadata.google.internal
CIDRS = 169.254.169.254/32, 10.0.0.0/8
RESOLVE_CIDRS = 10.50.0.0/16
PORTS = 80, 443
`)
	require.NoError(t, err)

	rules := loadRules(ruleSections(t, cfg, "egress.deny.metadata"), true)
	require.Len(t, rules, 1)
	rule := rules[0]
	assert.Equal(t, "metadata", rule.Name, "the rule name is the <name> part of [egress.deny.metadata]")
	assert.Equal(t, []string{"metadata.google.internal"}, rule.Domains)
	assert.Equal(t, []netip.Prefix{
		netip.MustParsePrefix("169.254.169.254/32"),
		netip.MustParsePrefix("10.0.0.0/8"),
	}, rule.CIDRs)
	assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("10.50.0.0/16")}, rule.ResolveCIDRs)
	require.Len(t, rule.Ports, 2, "PORTS = 80, 443 parses to two port ranges")
	assert.True(t, rule.Ports[0].Contains(80))
	assert.False(t, rule.Ports[0].Contains(443))
	assert.True(t, rule.Ports[1].Contains(443))
	assert.Contains(t, strings.Join(StartupProblems, "\n"), "RESOLVE_CIDRS is ignored on deny rules", "a deny rule carrying a pin warns that the pin does not weaken the deny")
}

func TestLoadRulesPorts(t *testing.T) {
	for _, tc := range []struct {
		ports               string
		covered, notCovered []uint16
	}{
		{ports: "80, 443", covered: []uint16{80, 443}, notCovered: []uint16{8080, 0}},
		{ports: "8080-8090", covered: []uint16{8080, 8085, 8090}, notCovered: []uint16{8079, 8091}},
		{ports: "*", covered: []uint16{0, 80, 65535}, notCovered: nil},
		{ports: "22", covered: []uint16{22}, notCovered: []uint16{80}},
	} {
		cfg, err := NewConfigProviderFromData("[egress.allow.a]\nDOMAINS = a.example.com\nPORTS = " + tc.ports + "\n")
		require.NoError(t, err)
		rules := loadRules(ruleSections(t, cfg, "egress.allow.a"), false)
		require.Len(t, rules, 1, "PORTS = %q", tc.ports)
		for _, p := range tc.covered {
			assert.Truef(t, portsContain(rules[0].Ports, p), "PORTS = %q should cover %d", tc.ports, p)
		}
		for _, p := range tc.notCovered {
			assert.Falsef(t, portsContain(rules[0].Ports, p), "PORTS = %q should not cover %d", tc.ports, p)
		}
	}
}

func TestLoadRulesKeepsSectionOrder(t *testing.T) {
	cfg, err := NewConfigProviderFromData(`
[egress.allow.b]
DOMAINS = b.example.com
[egress.deny.a]
DOMAINS = denied.example.com
[egress.allow.c]
CIDRS = 192.168.0.0/16
`)
	require.NoError(t, err)

	rules := loadRules(ruleSections(t, cfg, "egress.allow.b", "egress.deny.a", "egress.allow.c"), false)
	require.Len(t, rules, 3)
	assert.Equal(t, "b", rules[0].Name)
	assert.Equal(t, "a", rules[1].Name)
	assert.Equal(t, "c", rules[2].Name)
	assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("192.168.0.0/16")}, rules[2].CIDRs)
}

func TestLoadRulesDoesNotInheritParentKeys(t *testing.T) {
	cfg, err := NewConfigProviderFromData(`
[egress]
DOMAINS = parent.example.com
PORTS = 9999

[egress.allow.child]
CIDRS = 10.0.0.0/8
`)
	require.NoError(t, err)
	// section.Key() walks up to the parent sections by design, loadRules must
	// use ConfigSectionKey (own keys only) so they do not leak into the rule
	rules := loadRules(ruleSections(t, cfg, "egress.allow.child"), false)
	require.Len(t, rules, 1)
	assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}, rules[0].CIDRs)
	assert.Empty(t, rules[0].Domains, "DOMAINS of the parent [egress] section must not leak into the rule")
	assert.Empty(t, rules[0].Ports, "PORTS of the parent [egress] section must not leak into the rule")
}

func TestLoadRulesInvalidRuleIsFatal(t *testing.T) {
	defer test.MockVariableValue(&log.OsExiter, func(int) { panic("log.Fatal") })()
	defer test.MockVariableValue(&StartupProblems, nil)()
	// the [egress] section is new config, so any invalid rule — allow or deny —
	// stops the startup instead of being silently dropped; all bad rules are
	// reported before the fatal, so one startup shows every broken rule
	cfg, err := NewConfigProviderFromData(`
[egress.allow.bad1]
CIDRS = 0.0.0.0/0
[egress.deny.bad2]
DOMAINS = *
[egress.allow.good]
DOMAINS = good.example.com
`)
	require.NoError(t, err)
	assert.PanicsWithValue(t, "log.Fatal", func() {
		loadRules(ruleSections(t, cfg, "egress.allow.bad1", "egress.deny.bad2", "egress.allow.good"), false)
	})
	assert.Len(t, StartupProblems, 2, "each invalid rule is reported before the fatal")
}

func TestLoadRulesPassesKeysToNewRuleInOrder(t *testing.T) {
	// distinct values per key: a swapped argument order in loadRules shows up here
	cfg, err := NewConfigProviderFromData(`
[egress.allow.mixed]
DOMAINS = domains.example.com
CIDRS = 10.9.0.0/16
RESOLVE_CIDRS = 10.10.0.0/16
PORTS = 8080
`)
	require.NoError(t, err)

	rules := loadRules(ruleSections(t, cfg, "egress.allow.mixed"), false)
	require.Len(t, rules, 1)
	rule := rules[0]
	assert.Equal(t, []string{"domains.example.com"}, rule.Domains)
	assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("10.9.0.0/16")}, rule.CIDRs)
	assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("10.10.0.0/16")}, rule.ResolveCIDRs)
	require.Len(t, rule.Ports, 1)
	assert.True(t, rule.Ports[0].Contains(8080))
	assert.False(t, rule.Ports[0].Contains(80))
}

func TestLoadEgressFromEmpty(t *testing.T) {
	defer test.MockVariableValue(&Egress)()
	cfg, err := NewConfigProviderFromData("")
	require.NoError(t, err)
	loadEgressFrom(cfg)
	assert.Equal(t, policy.Lax, Egress.Default.Mode)
	assert.Empty(t, Egress.Default.Allow)
	assert.Empty(t, Egress.Default.Deny)
	assert.Equal(t, Egress.Default, Egress.Webhook, "consumers without a scope fall back to the default policy")
	assert.Equal(t, Egress.Default, Egress.Migrations)
}

func TestLoadEgressPreresolve(t *testing.T) {
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&EgressPreresolve, true)()
	defer test.MockVariableValue(&log.OsExiter, func(int) { panic("log.Fatal") })()

	t.Run("default on", func(t *testing.T) {
		cfg, err := NewConfigProviderFromData("")
		require.NoError(t, err)
		loadEgressFrom(cfg)
		assert.True(t, EgressPreresolve)
	})

	t.Run("new config", func(t *testing.T) {
		cfg, err := NewConfigProviderFromData("[egress]\nPRERESOLVE = false\n")
		require.NoError(t, err)
		loadEgressFrom(cfg)
		assert.False(t, EgressPreresolve)
	})

	t.Run("legacy installs can set it without defining egress", func(t *testing.T) {
		cfg, err := NewConfigProviderFromData("[egress]\nPRERESOLVE = false\n\n[migrations]\nBLOCKED_HOST_LIST = evil.com\n")
		require.NoError(t, err)
		loadEgressFrom(cfg) // no fatal: PRERESOLVE alone does not define [egress]
		assert.False(t, EgressPreresolve)
		require.Len(t, Egress.Migrations.Deny, 1, "the legacy mapping still applies")
	})
}

func TestLoadEgressFromRules(t *testing.T) {
	defer test.MockVariableValue(&Egress)()
	cfg, err := NewConfigProviderFromData(`
[egress]
MODE = strict

[egress.deny.metadata]
DOMAINS = metadata.google.internal

[egress.allow.partners]
DOMAINS = *.partner.com

[egress.allow.wireserver]
CIDRS = 169.254.170.2/32
PORTS = 80
`)
	require.NoError(t, err)
	loadEgressFrom(cfg)

	def := Egress.Default
	assert.Equal(t, policy.Strict, def.Mode)
	require.Len(t, def.Deny, 1)
	assert.Equal(t, "metadata", def.Deny[0].Name)
	assert.True(t, portsContain(def.Deny[0].Ports, 0), "a portless deny rule covers all ports")
	assert.True(t, portsContain(def.Deny[0].Ports, 65535))
	require.Len(t, def.Allow, 2, "allow rules load sorted by name")
	assert.Equal(t, "partners", def.Allow[0].Name)
	assert.True(t, portsContain(def.Allow[0].Ports, 80) && portsContain(def.Allow[0].Ports, 443), "a portless allow rule in strict mode covers the web ports")
	assert.False(t, portsContain(def.Allow[0].Ports, 8080))
	assert.Equal(t, "wireserver", def.Allow[1].Name)
	assert.True(t, portsContain(def.Allow[1].Ports, 80) && !portsContain(def.Allow[1].Ports, 443), "an explicit PORTS is kept")
	assert.Equal(t, def, Egress.Webhook)
	assert.Equal(t, def, Egress.Migrations)
}

func TestLoadEgressFromLaxAllowCoversAllPorts(t *testing.T) {
	defer test.MockVariableValue(&Egress)()
	cfg, err := NewConfigProviderFromData(`
[egress]
[egress.allow.partners]
DOMAINS = *.partner.com
`)
	require.NoError(t, err)
	loadEgressFrom(cfg)
	require.Len(t, Egress.Default.Allow, 1)
	assert.True(t, portsContain(Egress.Default.Allow[0].Ports, 8080), "a portless allow rule in lax mode covers every port")
}

func TestLoadEgressFromScopes(t *testing.T) {
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	cfg, err := NewConfigProviderFromData(`
[egress]
MODE = strict

[egress.deny.metadata]
DOMAINS = metadata.google.internal

[egress.allow.partners]
DOMAINS = *.partner.com

[egress.scopes.webhook]
MODE = lax

[egress.scopes.webhook.allow.hooks]
DOMAINS = hooks.example.com

[egress.scopes.webhook.deny.evil]
DOMAINS = evil.example.com
`)
	require.NoError(t, err)
	loadEgressFrom(cfg)

	def := Egress.Default
	hook := Egress.Webhook
	assert.Equal(t, policy.Lax, hook.Mode, "the scope's own MODE replaces the global strict")
	require.Len(t, hook.Allow, 2, "the global allow base is inherited, the scope's own rule is added")
	assert.Equal(t, def.Allow[0].Name, hook.Allow[0].Name, "the global allow base is inherited")
	assert.Equal(t, def.Allow[0].Domains, hook.Allow[0].Domains)
	assert.Equal(t, "hooks", hook.Allow[1].Name)
	assert.True(t, portsContain(hook.Allow[1].Ports, 8080), "the scope's portless rule resolves with the scope's lax mode")
	assert.True(t, portsContain(hook.Allow[0].Ports, 8080), "the inherited portless rule resolves with the scope's lax mode, not the global strict one")
	assert.False(t, portsContain(def.Allow[0].Ports, 8080), "the default policy resolves the same rule with the global strict mode")
	require.Len(t, hook.Deny, 2)
	assert.Equal(t, "metadata", hook.Deny[0].Name, "the global deny floor is inherited")
	assert.Equal(t, "evil", hook.Deny[1].Name)
	assert.Equal(t, "egress.allow", def.AllowKey)
	assert.Equal(t, "egress.deny", def.DenyKey)
	assert.Equal(t, "egress.scopes.webhook.allow", hook.AllowKey)
	assert.Equal(t, "egress.scopes.webhook.deny", hook.DenyKey)

	assert.Equal(t, def, Egress.Migrations, "migrations has no scope: the default policy")
}

func TestLoadEgressFromUnknownSectionIsFatal(t *testing.T) {
	for _, section := range []string{"egress.denied.x", "egress.deny", "egress.deny.evil.com", "egress.scopes.migration", "egress.scopes.migration.deny.x"} {
		t.Run(section, func(t *testing.T) {
			defer test.MockVariableValue(&Egress)()
			defer test.MockVariableValue(&log.OsExiter, func(int) { panic("log.Fatal") })()
			cfg, err := NewConfigProviderFromData("[" + section + "]\nDOMAINS = evil.com\n")
			require.NoError(t, err)
			assert.PanicsWithValue(t, "log.Fatal", func() { loadEgressFrom(cfg) }, "a dropped deny rule would allow a blocked host")
		})
	}
}

func TestLoadEgressFromScopeRulesWithoutScopeSection(t *testing.T) {
	defer test.MockVariableValue(&Egress)()
	cfg, err := NewConfigProviderFromData(`
[egress]
MODE = strict

[egress.deny.metadata]
DOMAINS = metadata.google.internal

[egress.scopes.webhook.allow.hooks]
DOMAINS = hooks.example.com
`)
	require.NoError(t, err)
	loadEgressFrom(cfg)
	hook := Egress.Webhook
	assert.Equal(t, policy.Strict, hook.Mode, "no own MODE: the global one is inherited")
	require.Len(t, hook.Allow, 1)
	assert.Equal(t, "hooks", hook.Allow[0].Name, "rule sections without their own scope section still configure it")
	require.Len(t, hook.Deny, 1)
	assert.Equal(t, "metadata", hook.Deny[0].Name)
	assert.Equal(t, Egress.Default, Egress.Migrations)
}

func TestLoadEgressFromInvalidModeIsFatal(t *testing.T) {
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&log.OsExiter, func(int) { panic("log.Fatal") })()
	cfg, err := NewConfigProviderFromData("[egress]\nMODE = banana\n")
	require.NoError(t, err)
	assert.PanicsWithValue(t, "log.Fatal", func() { loadEgressFrom(cfg) })
}

func TestLoadEgressLegacyFrom(t *testing.T) {
	defer test.MockVariableValue(&Egress)()
	cfg, err := NewConfigProviderFromData(`
[security]
EGRESS_MODE = strict
ALLOWED_HOST_LIST = example.com:8080, 10.0.0.0/8

[webhook]
ALLOWED_HOST_LIST = hooks.example.com

[migrations]
EGRESS_MODE = lax
ALLOWED_HOST_LIST = github.com
BLOCKED_HOST_LIST = evil.com:25
`)
	require.NoError(t, err)

	loadEgressFrom(cfg) // wires the legacy mapping in

	def := Egress.Default
	assert.Equal(t, policy.Strict, def.Mode)
	require.Len(t, def.Allow, 2, "one legacy entry becomes one rule")
	assert.Equal(t, "security.ALLOWED_HOST_LIST", def.Allow[0].Name)
	assert.Equal(t, "security.ALLOWED_HOST_LIST", def.AllowKey)
	assert.Equal(t, "", def.DenyKey, "the legacy [security] section has no deny list")
	assert.Equal(t, []string{"example.com", "**.example.com"}, def.Allow[0].Domains, "a bare legacy name keeps its v28 meaning: the host and subdomains at any depth")
	assert.True(t, portsContain(def.Allow[0].Ports, 8080) && !portsContain(def.Allow[0].Ports, 80), "the embedded port survives the mapping")
	assert.Equal(t, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}, def.Allow[1].CIDRs)
	assert.True(t, portsContain(def.Allow[1].Ports, 80) && portsContain(def.Allow[1].Ports, 443), "a portless entry gets the mode default ports")

	hook := Egress.Webhook
	assert.Equal(t, policy.Strict, hook.Mode)
	require.Len(t, hook.Allow, 1)
	assert.Equal(t, []string{"hooks.example.com", "**.hooks.example.com"}, hook.Allow[0].Domains)
	assert.Equal(t, "webhook.ALLOWED_HOST_LIST", hook.AllowKey)

	mig := Egress.Migrations
	assert.Equal(t, policy.Lax, mig.Mode, "an explicit [migrations] EGRESS_MODE wins for its scope")
	require.Len(t, mig.Allow, 1)
	assert.Equal(t, []string{"github.com", "**.github.com"}, mig.Allow[0].Domains)
	require.Len(t, mig.Deny, 1)
	assert.Equal(t, []string{"evil.com", "**.evil.com"}, mig.Deny[0].Domains)
	assert.True(t, portsContain(mig.Deny[0].Ports, 25) && !portsContain(mig.Deny[0].Ports, 80))
	assert.Equal(t, "migrations.ALLOWED_HOST_LIST", mig.AllowKey)
	assert.Equal(t, "migrations.BLOCKED_HOST_LIST", mig.DenyKey)
}

// A legacy key combined with any [egress] key stops the startup: silently
// dropping the legacy lists fails open for deny lists and strict mode.
func TestLoadEgressLegacyKeysCombinedWithEgressAreFatal(t *testing.T) {
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	defer test.MockVariableValue(&log.OsExiter, func(int) { panic("log.Fatal") })()

	for _, tc := range []struct {
		name string
		cfg  string
	}{
		{"mode", "[egress]\nMODE = strict\n\n[security]\nEGRESS_MODE = lax\n"},
		{"security allow list", "[egress]\nMODE = strict\n\n[security]\nALLOWED_HOST_LIST = old.example.com\n"},
		{"webhook allow list", "[egress.allow.new]\nDOMAINS = new.example.com\n\n[webhook]\nALLOWED_HOST_LIST = hooks.example.com\n"},
		{"migrations deny list", "[egress]\nMODE = lax\n\n[migrations]\nBLOCKED_HOST_LIST = evil.com\n"},
		{"fallback key", "[egress]\nMODE = lax\n\n[migrations]\nALLOWED_DOMAINS = github.com\n"},
		{"empty mode still defines egress", "[egress]\nMODE =\n\n[security]\nEGRESS_MODE = strict\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := NewConfigProviderFromData(tc.cfg)
			require.NoError(t, err)
			assert.PanicsWithValue(t, "log.Fatal", func() { loadEgressFrom(cfg) })
		})
	}
}

// The legacy mapping keeps the old entry grammar: embedded ports survive, one
// entry becomes one rule, and domain patterns keep their v28 meaning. CIDR and
// address entries get the same validation as the new syntax — v28.5.0 rejected
// host bits and zones too — and domain patterns are validated by NewRule; on
// deny lists an invalid entry is fatal, as a dropped block entry would allow a
// blocked host. These tests lock that in so it stays a decision.
func TestLegacyEntryRuleMapsEntries(t *testing.T) {
	for _, tc := range []struct {
		entry   string
		domains []string
		cidrs   []string
	}{
		{entry: "example.com", domains: []string{"example.com", "**.example.com"}}, // v28 bare name: host + subdomains at any depth
		{entry: "*.example.com", domains: []string{"**.example.com"}},              // v28 wildcard: subdomains at any depth, apex excluded
		{entry: ".example.com", domains: []string{"**.example.com"}},               // legacy leading dot: subdomains at any depth, apex excluded
		{entry: "**.example.com", domains: []string{"**.example.com"}},             // rejected in v28, supported by the new matcher
		{entry: "10.0.0.0/8", cidrs: []string{"10.0.0.0/8"}},
		{entry: "::ffff:8.8.8.8", cidrs: []string{"8.8.8.8/32"}}, // a 4in6 literal maps to its IPv4 form, as v28.5.0 did
	} {
		t.Run(tc.entry, func(t *testing.T) {
			rule, err := legacyEntryRule(tc.entry, policy.Lax, false)
			require.NoError(t, err, "the legacy mapping accepts %q", tc.entry)
			if tc.domains != nil {
				assert.Equal(t, tc.domains, rule.Domains, tc.entry)
			}
			if tc.cidrs != nil {
				require.Len(t, rule.CIDRs, 1, tc.entry)
				assert.Equal(t, tc.cidrs[0], rule.CIDRs[0].String(), tc.entry)
			}
		})
	}
}

// entries with invalid grammar (host bits, zones) or that would map to a
// catch-all or to a rule that can never match a dialed host are rejected: on a
// deny list a dead entry would let a blocked host through, on an allow list a
// catch-all would allow everything. Domain patterns get the new-syntax
// validation, so glob metacharacters and non-ASCII runes are rejected here too.
func TestLegacyEntryRuleRejectsInvalidEntries(t *testing.T) {
	for _, entry := range []string{"*", "0.0.0.0/0", "::/0", "external", "[]", "[]:8080", "example.com:80:90", "exa*mple.com", "foo/bar", "exa?mple.com", "münich.com", "exa mple.com", "10.0.0.1/8", "fe80::1%eth0", "192.168.1", "10.0.0.256"} {
		t.Run(entry, func(t *testing.T) {
			_, err := legacyEntryRule(entry, policy.Lax, false)
			assert.Error(t, err)
			_, err = legacyEntryRule(entry, policy.Lax, true)
			assert.Error(t, err)
		})
	}
}

func TestLoadEgressLegacyDenyListInvalidEntryIsFatal(t *testing.T) {
	for _, entry := range []string{"0.0.0.0/0", "*", "example.com:80:90", "exa*mple.com", "foo/bar", "10.0.0.1/8", "fe80::1%eth0", "192.168.1", "10.0.0.256"} {
		t.Run(entry, func(t *testing.T) {
			defer test.MockVariableValue(&Egress)()
			defer test.MockVariableValue(&log.OsExiter, func(int) { panic("log.Fatal") })()
			cfg, err := NewConfigProviderFromData("[migrations]\nBLOCKED_HOST_LIST = " + entry + "\n")
			require.NoError(t, err)
			assert.PanicsWithValue(t, "log.Fatal", func() { loadEgressFrom(cfg) }, "a deny entry that can never match stops the startup")
		})
	}
}

func TestLoadEgressLegacyAllowListSkipsCatchAll(t *testing.T) {
	// an erroring allow entry is dropped with a startup problem, never applied
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	cfg, err := NewConfigProviderFromData("[security]\nALLOWED_HOST_LIST = 0.0.0.0/0, example.com\n")
	require.NoError(t, err)
	loadEgressFrom(cfg)
	require.Len(t, Egress.Default.Allow, 1, "the catch-all entry is dropped, not applied")
	assert.Equal(t, []string{"example.com", "**.example.com"}, Egress.Default.Allow[0].Domains)
	assert.Contains(t, strings.Join(StartupProblems, "\n"), "0.0.0.0/0")
}

func TestLoadEgressLegacyDenyListUnparseableIsFatal(t *testing.T) {
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&log.OsExiter, func(int) { panic("log.Fatal") })()
	cfg, err := NewConfigProviderFromData("[migrations]\nBLOCKED_HOST_LIST = evil.com:\n")
	require.NoError(t, err)
	assert.PanicsWithValue(t, "log.Fatal", func() { loadEgressFrom(cfg) }, "a deny entry that fails to parse stops the startup")
}

func TestLoadEgressLegacyFromEmpty(t *testing.T) {
	defer test.MockVariableValue(&Egress)()
	cfg, err := NewConfigProviderFromData("")
	require.NoError(t, err)
	loadEgressFrom(cfg)
	assert.Equal(t, policy.Lax, Egress.Default.Mode)
	assert.Empty(t, Egress.Default.Allow)
	assert.Equal(t, Egress.Default.Mode, Egress.Webhook.Mode)
	assert.Empty(t, Egress.Webhook.Allow)
	assert.Equal(t, Egress.Default.Mode, Egress.Migrations.Mode)
	assert.Empty(t, Egress.Migrations.Allow)
}

func TestLoadEgressLegacyMigrationsDoNotInheritSecurity(t *testing.T) {
	// v28.5.0 took the migrations policy only from [migrations] keys: webhooks
	// fell back to [security], migrations did not
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	clearProxyEnv(t)
	cfg, err := NewConfigProviderFromData(`
[security]
EGRESS_MODE = strict
ALLOWED_HOST_LIST = internal.corp
`)
	require.NoError(t, err)
	loadEgressFrom(cfg)
	assert.Equal(t, policy.Strict, Egress.Default.Mode)
	assert.Equal(t, policy.Strict, Egress.Webhook.Mode, "webhooks fell back to [security] in v28.5.0")
	require.Len(t, Egress.Webhook.Allow, 1)
	assert.Equal(t, "security.ALLOWED_HOST_LIST", Egress.Webhook.AllowKey, "the fallback names the key the list came from")
	assert.Equal(t, policy.Lax, Egress.Migrations.Mode, "migrations kept their own lax default in v28.5.0")
	assert.Empty(t, Egress.Migrations.Allow, "migrations did not inherit the [security] list in v28.5.0")
	assert.Empty(t, Egress.Migrations.Deny)
	assert.Equal(t, "", Egress.Migrations.AllowKey)
	assert.Empty(t, StartupProblems)
}

func TestLoadEgressLegacyMapsFallbackKeys(t *testing.T) {
	// the deprecated [migrations] fallback keys still map the way v28.5.0
	// honored them, and warn as deprecated like v28.5.0 did
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	cfg, err := NewConfigProviderFromData(`
[migrations]
ALLOWED_DOMAINS = github.com
BLOCKED_DOMAINS = gitlab.com
ALLOW_LOCALNETWORKS = true
`)
	require.NoError(t, err)
	loadEgressFrom(cfg)
	problems := strings.Join(StartupProblems, "\n")
	assert.Equal(t, 3, strings.Count(problems, "is deprecated"), "each fallback key warns as deprecated")
	assert.Equal(t, policy.Strict, Egress.Migrations.Mode, "ALLOWED_DOMAINS without EGRESS_MODE forced strict in v28.5.0")
	require.Len(t, Egress.Migrations.Allow, 3, "the ALLOWED_DOMAINS host and the two local ranges")
	assert.Equal(t, []string{"github.com", "**.github.com"}, Egress.Migrations.Allow[0].Domains)
	assert.True(t, portsContain(Egress.Migrations.Allow[0].Ports, 8080), "ALLOWED_DOMAINS entries mapped on any port, not the mode default")
	assert.Equal(t, "migrations.ALLOWED_DOMAINS", Egress.Migrations.Allow[0].Name, "the rule names the key it was read from")
	assert.Equal(t, "migrations.ALLOW_LOCALNETWORKS", Egress.Migrations.Allow[1].Name)
	assert.Equal(t, "migrations.ALLOWED_DOMAINS, migrations.ALLOW_LOCALNETWORKS", Egress.Migrations.AllowKey)
	require.Len(t, Egress.Migrations.Deny, 1)
	assert.Equal(t, []string{"gitlab.com", "**.gitlab.com"}, Egress.Migrations.Deny[0].Domains)
	assert.Equal(t, "migrations.BLOCKED_DOMAINS", Egress.Migrations.Deny[0].Name)
	assert.Equal(t, "migrations.BLOCKED_DOMAINS", Egress.Migrations.DenyKey)
}

func TestLoadEgressLegacyFallbackYieldsToReplacement(t *testing.T) {
	// the fallbacks apply only while the replacement key is unset, as in v28.5.0
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	cfg, err := NewConfigProviderFromData(`
[migrations]
EGRESS_MODE = lax
ALLOWED_HOST_LIST = example.org
ALLOWED_DOMAINS = github.com
BLOCKED_HOST_LIST = example.net
BLOCKED_DOMAINS = gitlab.com
ALLOW_LOCALNETWORKS = true
`)
	require.NoError(t, err)
	loadEgressFrom(cfg)
	assert.Equal(t, policy.Lax, Egress.Migrations.Mode, "an explicit EGRESS_MODE wins over the ALLOWED_DOMAINS strict forcing")
	require.Len(t, Egress.Migrations.Allow, 1)
	assert.Equal(t, []string{"example.org", "**.example.org"}, Egress.Migrations.Allow[0].Domains, "ALLOWED_HOST_LIST wins over ALLOWED_DOMAINS and ALLOW_LOCALNETWORKS")
	require.Len(t, Egress.Migrations.Deny, 1)
	assert.Equal(t, []string{"example.net", "**.example.net"}, Egress.Migrations.Deny[0].Domains, "BLOCKED_HOST_LIST wins over BLOCKED_DOMAINS")
	assert.Equal(t, "migrations.ALLOWED_HOST_LIST", Egress.Migrations.AllowKey)
	assert.Equal(t, "migrations.BLOCKED_HOST_LIST", Egress.Migrations.DenyKey)
}

func TestLoadEgressLegacyAllowLocalnetworksAlone(t *testing.T) {
	// v28.5.0 defaulted ALLOW_LOCALNETWORKS to false; explicit true added the
	// private and loopback ranges on any port, without forcing strict (that
	// forcing came from ALLOWED_DOMAINS hosts alone)
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	cfg, err := NewConfigProviderFromData("[migrations]\nALLOW_LOCALNETWORKS = true\n")
	require.NoError(t, err)
	loadEgressFrom(cfg)
	assert.Equal(t, policy.Lax, Egress.Migrations.Mode, "no ALLOWED_DOMAINS hosts, so no strict forcing")
	require.Len(t, Egress.Migrations.Allow, 2, "the private and loopback ranges")
	assert.True(t, portsContain(Egress.Migrations.Allow[0].Ports, 8080), "local ranges mapped on any port, as v28.5.0 did")
	assert.True(t, portsContain(Egress.Migrations.Allow[1].Ports, 8080))
	assert.Equal(t, "migrations.ALLOW_LOCALNETWORKS", Egress.Migrations.Allow[0].Name)
	assert.Equal(t, "migrations.ALLOW_LOCALNETWORKS", Egress.Migrations.AllowKey)
	assert.Empty(t, Egress.Migrations.Deny)
	assert.Contains(t, strings.Join(StartupProblems, "\n"), "ALLOW_LOCALNETWORKS is deprecated")
}

func TestLoadEgressLegacyAllowedDomainsWithExplicitMode(t *testing.T) {
	// an explicit EGRESS_MODE skips the ALLOWED_DOMAINS strict forcing, but the
	// entries still map, on any port as v28.5.0 did
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	cfg, err := NewConfigProviderFromData(`
[migrations]
EGRESS_MODE = lax
ALLOWED_DOMAINS = github.com
`)
	require.NoError(t, err)
	loadEgressFrom(cfg)
	assert.Equal(t, policy.Lax, Egress.Migrations.Mode, "an explicit EGRESS_MODE skips the strict forcing")
	require.Len(t, Egress.Migrations.Allow, 1)
	assert.Equal(t, []string{"github.com", "**.github.com"}, Egress.Migrations.Allow[0].Domains)
	assert.True(t, portsContain(Egress.Migrations.Allow[0].Ports, 8080), "ALLOWED_DOMAINS entries mapped on any port")
	assert.Equal(t, "migrations.ALLOWED_DOMAINS", Egress.Migrations.AllowKey)
}

func TestLoadEgressWarnsOnDeadAllowRules(t *testing.T) {
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	cfg, err := NewConfigProviderFromData(`
[egress]
MODE = lax

[egress.allow.hostname-only]
DOMAINS = internal.corp

[egress.allow.reserved]
CIDRS = 224.0.0.0/4

[egress.allow.fine]
DOMAINS = example.com
RESOLVE_CIDRS = 10.0.0.0/8
`)
	require.NoError(t, err)
	loadEgressFrom(cfg)
	problems := strings.Join(StartupProblems, "\n")
	assert.Contains(t, problems, "never matches in lax mode", "the hostname-only lax rule warns")
	assert.Contains(t, problems, "reserved-floor", "the reserved-floor rule warns")
}

func TestLoadEgressLegacyWarnsOnDeadAllowRules(t *testing.T) {
	// legacy-mapped rules get the dead-rule warning too, and each entry of one
	// list warns even though they all share the list's name
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	cfg, err := NewConfigProviderFromData("[security]\nALLOWED_HOST_LIST = internal.corp, 224.0.0.0/4\n")
	require.NoError(t, err)
	loadEgressFrom(cfg)
	problems := strings.Join(StartupProblems, "\n")
	assert.Contains(t, problems, "internal.corp", "the lax hostname-only legacy entry warns")
	assert.Contains(t, problems, "224.0.0.0/4", "the reserved-floor legacy entry warns")
}

func TestLoadEgressDeadAllowRuleWarningsAreExact(t *testing.T) {
	t.Run("strict DOMAINS branch keeps a reserved-CIDRS rule alive", func(t *testing.T) {
		defer test.MockVariableValue(&Egress)()
		defer test.MockVariableValue(&StartupProblems, nil)()
		clearProxyEnv(t)
		cfg, err := NewConfigProviderFromData(`
[egress]
MODE = strict
[egress.allow.mixed]
DOMAINS = example.com
CIDRS = 224.0.0.0/4
`)
		require.NoError(t, err)
		loadEgressFrom(cfg)
		assert.Empty(t, StartupProblems, "in strict mode the DOMAINS branch can still allow, no warning")
	})

	t.Run("reserved-floor pin never matches in either mode", func(t *testing.T) {
		defer test.MockVariableValue(&Egress)()
		defer test.MockVariableValue(&StartupProblems, nil)()
		clearProxyEnv(t)
		cfg, err := NewConfigProviderFromData(`
[egress.allow.pinned]
DOMAINS = example.com
RESOLVE_CIDRS = 224.0.0.0/4
`)
		require.NoError(t, err)
		loadEgressFrom(cfg)
		assert.Contains(t, strings.Join(StartupProblems, "\n"), "reserved-floor RESOLVE_CIDRS", "a pin inside the reserved floor is unsatisfiable, reserved is denied before the gate")
	})

	t.Run("lax mixed rule is dead on both branches", func(t *testing.T) {
		defer test.MockVariableValue(&Egress)()
		defer test.MockVariableValue(&StartupProblems, nil)()
		clearProxyEnv(t)
		cfg, err := NewConfigProviderFromData(`
[egress.allow.mixedlax]
DOMAINS = example.com
CIDRS = 224.0.0.0/4
`)
		require.NoError(t, err)
		loadEgressFrom(cfg)
		assert.Contains(t, strings.Join(StartupProblems, "\n"), "never matches in lax mode", "lax kills the DOMAINS branch and the reserved floor kills the CIDRS branch")
	})
}

func TestLoadEgressStrictHostnameOnlyAllowDoesNotWarn(t *testing.T) {
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	clearProxyEnv(t)
	cfg, err := NewConfigProviderFromData(`
[egress]
MODE = strict
[egress.allow.hosts]
DOMAINS = example.com
`)
	require.NoError(t, err)
	loadEgressFrom(cfg)
	assert.Empty(t, StartupProblems, "in strict mode a DOMAINS-only allow rule can match, no warning")
}

// clearProxyEnv unsets the proxy environment variables so warnings that read
// them stay deterministic whatever the test environment has set
func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, env := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(env, "")
	}
}

func TestEgressProxyWarning(t *testing.T) {
	defer test.MockVariableValue(&Egress)()
	defer test.MockVariableValue(&StartupProblems, nil)()
	clearProxyEnv(t)

	t.Run("no proxy configured stays silent", func(t *testing.T) {
		cfg, err := NewConfigProviderFromData("")
		require.NoError(t, err)
		loadEgressFrom(cfg)
		assert.Empty(t, egressProxyWarning(cfg))
		assert.Empty(t, StartupProblems)
	})

	t.Run("every configured source is named", func(t *testing.T) {
		t.Setenv("HTTPS_PROXY", "http://proxy.corp:8080")
		cfg, err := NewConfigProviderFromData(`
[proxy]
PROXY_ENABLED = true
[webhook]
PROXY_URL = http://proxy.corp:8080
[git.config]
http.proxy = http://proxy.corp:8080
`)
		require.NoError(t, err)
		loadEgressFrom(cfg)
		warning := egressProxyWarning(cfg)
		assert.Contains(t, warning, "[proxy] PROXY_ENABLED")
		assert.Contains(t, warning, "[webhook] PROXY_URL")
		assert.Contains(t, warning, "[git.config] http.proxy")
		assert.Contains(t, warning, "HTTPS_PROXY")
		assert.Contains(t, warning, "the proxy's responsibility", "the warning states where the rebinding risk lies")
		assert.Empty(t, StartupProblems, "a configured proxy is not a startup problem")
	})
}
