// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"gitea.dev/modules/egress/policy"
	"gitea.dev/modules/log"
)

// egressSectionDefined reports whether the config has a real [egress] section:
// its own MODE key or any allow/deny/scopes child sections
func egressSectionDefined(rootCfg ConfigProvider) bool {
	sec, err := rootCfg.GetSection("egress")
	if err != nil {
		return false
	}
	return ConfigSectionKey(sec, "MODE") != nil || len(sec.ChildSections()) > 0
}

// legacyEgressKeys are the pre-[egress] keys the legacy mapping reads, with the
// [egress] replacement each one moves to
var legacyEgressKeys = []struct{ section, key, replacement string }{
	{"security", "EGRESS_MODE", "[egress] MODE"},
	{"security", "ALLOWED_HOST_LIST", "[egress.allow.<name>] DOMAINS"},
	{"webhook", "ALLOWED_HOST_LIST", "[egress.scopes.webhook.allow.<name>] DOMAINS"},
	{"migrations", "EGRESS_MODE", "[egress.scopes.migrations] MODE"},
	{"migrations", "ALLOWED_HOST_LIST", "[egress.scopes.migrations.allow.<name>] DOMAINS"},
	{"migrations", "BLOCKED_HOST_LIST", "[egress.scopes.migrations.deny.<name>] DOMAINS"},
}

// legacyFallbackKeys are deprecated [migrations] keys v28.5.0 still honored as
// fallbacks while their replacement key was unset: ALLOWED_DOMAINS built the
// allow list with every entry on any port and forced strict mode when
// EGRESS_MODE was unset, ALLOW_LOCALNETWORKS added the local ranges, and
// BLOCKED_DOMAINS served as the BLOCKED_HOST_LIST default. They map the same
// way here and warn as deprecated, like v28.5.0 did.
var legacyFallbackKeys = []struct{ key, replacement string }{
	{"ALLOWED_DOMAINS", "[egress.scopes.migrations.allow.<name>] DOMAINS"},
	{"BLOCKED_DOMAINS", "[egress.scopes.migrations.deny.<name>] DOMAINS"},
	{"ALLOW_LOCALNETWORKS", "[egress.scopes.migrations.allow.<name>] CIDRS = private, loopback"},
}

// loadEgressLegacyFrom maps the pre-[egress] host lists into rules, only when no
// [egress] section is defined — explicit new config wins wholesale, and every set
// legacy key then gets a warning that it will not work. One list entry becomes one
// rule, so embedded ports survive the mapping.
func loadEgressLegacyFrom(rootCfg ConfigProvider) {
	if egressSectionDefined(rootCfg) {
		for _, k := range legacyEgressKeys {
			if ConfigSectionKeyString(rootCfg.Section(k.section), k.key) != "" {
				LogStartupProblem(1, log.ERROR, "[%s] %s is set but will not work because [egress] is defined, use %s instead", k.section, k.key, k.replacement)
			}
		}
		for _, k := range legacyFallbackKeys {
			if ConfigSectionKeyString(rootCfg.Section("migrations"), k.key) != "" {
				LogStartupProblem(1, log.ERROR, "[migrations] %s is set but will not work because [egress] is defined, use %s instead", k.key, k.replacement)
			}
		}
		return
	}
	for _, k := range legacyFallbackKeys {
		if ConfigSectionKeyString(rootCfg.Section("migrations"), k.key) != "" {
			LogStartupProblem(1, log.ERROR, "[migrations] %s is deprecated, use %s instead", k.key, k.replacement)
		}
	}

	secMode := ConfigSectionKeyString(rootCfg.Section("security"), "EGRESS_MODE")
	secAllow := ConfigSectionKeyString(rootCfg.Section("security"), "ALLOWED_HOST_LIST")
	hookAllow := ConfigSectionKeyString(rootCfg.Section("webhook"), "ALLOWED_HOST_LIST")
	migSec := rootCfg.Section("migrations")
	migMode := ConfigSectionKeyString(migSec, "EGRESS_MODE")
	migAllow := ConfigSectionKeyString(migSec, "ALLOWED_HOST_LIST")
	migBlock := ConfigSectionKeyString(migSec, "BLOCKED_HOST_LIST")

	// the v28.5.0 fallbacks, honored only while the replacement key is unset
	if migAllow == "" {
		var hosts []string
		for entry := range strings.SplitSeq(ConfigSectionKeyString(migSec, "ALLOWED_DOMAINS"), ",") {
			if entry = strings.TrimSpace(entry); entry != "" {
				hosts = append(hosts, entry+":*") // v28.5.0 allowed ALLOWED_DOMAINS hosts on any port
			}
		}
		if len(hosts) > 0 && ConfigSectionKey(migSec, "EGRESS_MODE") == nil {
			migMode = "strict" // v28.5.0 forced strict: ALLOWED_DOMAINS allowed only its hosts
		}
		if ConfigSectionKeyBool(migSec, "ALLOW_LOCALNETWORKS", false) {
			hosts = append(hosts, "private:*", "loopback:*")
		}
		migAllow = strings.Join(hosts, ",")
	}
	if migBlock == "" {
		migBlock = ConfigSectionKeyString(migSec, "BLOCKED_DOMAINS")
	}

	def := Egress.Default
	if secMode != "" {
		def.Mode = parseEgressMode(secMode)
	}
	if rules := legacyEgressRules("security.ALLOWED_HOST_LIST", secAllow, def.Mode, false); len(rules) > 0 {
		def.Allow = append(def.Allow, rules...)
	}
	Egress.Default = def

	if hookAllow != "" {
		Egress.Webhook = EgressPolicy{Mode: def.Mode, Allow: legacyEgressRules("webhook.ALLOWED_HOST_LIST", hookAllow, def.Mode, false)}
	} else {
		Egress.Webhook = def.Clone() // an unset [webhook] list already fell back to [security]
	}

	// v28.5.0 took the migrations mode only from [migrations] EGRESS_MODE
	// (default lax) and never inherited the [security] list or mode, unlike
	// webhooks which fell back to [security]
	mode := policy.Lax
	if migMode != "" {
		mode = parseEgressMode(migMode)
	}
	Egress.Migrations = EgressPolicy{
		Mode:  mode,
		Allow: legacyEgressRules("migrations.ALLOWED_HOST_LIST", migAllow, mode, false),
		Deny:  legacyEgressRules("migrations.BLOCKED_HOST_LIST", migBlock, mode, true),
	}
}

// legacyEgressRules converts one legacy comma separated host list into rules, one
// entry per rule; origin names the list in denial messages. CIDR and address
// entries get the same validation as the new syntax (no catch-alls, host bits
// or zones — v28.5.0 rejected those too), domain patterns get the new-syntax
// validation via NewRule, but an entry that fails to parse — or that could only
// map to a catch-all or never-matching rule — stops the startup on deny lists,
// as a dropped block entry would allow a blocked host.
func legacyEgressRules(origin, hostList string, mode policy.Mode, isDeny bool) []policy.Rule {
	rules := []policy.Rule{}
	for entry := range strings.SplitSeq(hostList, ",") {
		if entry = strings.TrimSpace(entry); entry == "" {
			continue
		}
		rule, err := legacyEntryRule(entry, mode, isDeny)
		if err != nil {
			if isDeny {
				log.Fatal("%s has an invalid entry %q, fix it so no blocked host is allowed: %v", origin, entry, err)
			}
			LogStartupProblem(1, log.ERROR, "%s ignores an invalid entry %q: %v", origin, entry, err)
			continue
		}
		rule.Name = origin
		rules = append(rules, rule)
	}
	return rules
}

// legacyEntryRule parses one legacy host-list entry into exactly one rule: embedded
// port syntax survives, a portless entry gets the mode's default ports, named range
// aliases are unwrapped by the rule itself. Domain patterns keep their v28 meaning
// (legacyDomainPatterns) and are validated by NewRule; catch-alls and targets that
// could never match a dialed host are rejected, like the new rule syntax does.
func legacyEntryRule(entry string, mode policy.Mode, isDeny bool) (policy.Rule, error) {
	target, portSpec, err := splitLegacyEntry(entry)
	if err != nil {
		return policy.Rule{}, err
	}
	portItems, err := legacyPortItems(portSpec)
	if err != nil {
		return policy.Rule{}, fmt.Errorf("invalid port syntax on entry %q: %w", entry, err)
	}

	target = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(target), "."))
	if strings.HasPrefix(target, ".") { // legacy leading dot: subdomains at any depth, apex excluded
		target = "**" + target
	}
	if target == policy.AliasPrivate || target == policy.AliasLoopback {
		rule, err := policy.NewRule(policy.RuleSpec{CIDRs: []string{target}, Ports: portItems})
		if err != nil {
			return policy.Rule{}, err
		}
		return withDefaultPorts(rule, mode, isDeny), nil
	}

	if prefix, err := netip.ParsePrefix(target); err == nil {
		if prefix.Bits() == 0 {
			return policy.Rule{}, fmt.Errorf("catch-all CIDR %q covers every address and is not allowed", target)
		}
		if masked := prefix.Masked(); masked != prefix {
			return policy.Rule{}, fmt.Errorf("invalid CIDR %q: host bits must be zero, use %q", target, masked)
		}
		return legacyCIDRRule(policy.Rule{CIDRs: []netip.Prefix{prefix}}, portItems, mode, isDeny)
	}
	if addr, err := netip.ParseAddr(target); err == nil {
		if addr.Zone() != "" {
			return policy.Rule{}, fmt.Errorf("invalid address %q: address zone is not dialable", target)
		}
		addr = addr.Unmap() // a 4in6 literal maps to its IPv4 form, as v28.5.0 did
		return legacyCIDRRule(policy.Rule{CIDRs: []netip.Prefix{netip.PrefixFrom(addr, addr.BitLen())}}, portItems, mode, isDeny)
	}
	switch target {
	case "":
		return policy.Rule{}, errors.New("empty host")
	case "*":
		return policy.Rule{}, errors.New("catch-all host pattern is not allowed")
	case "external":
		return policy.Rule{}, errors.New(`the "external" builtin was replaced by egress MODE = lax`)
	}
	// Domain pattern: delegate to NewRule so legacy entries get the same
	// validation as the new syntax — misplaced wildcards, glob metacharacters
	// and non-ASCII runes are rejected instead of silently never matching.
	rule, err := policy.NewRule(policy.RuleSpec{Domains: legacyDomainPatterns(target), Ports: portItems})
	if err != nil {
		return policy.Rule{}, err
	}
	return withDefaultPorts(rule, mode, isDeny), nil
}

// withDefaultPorts fills the ports of a portless rule with the mode default
func withDefaultPorts(rule policy.Rule, mode policy.Mode, isDeny bool) policy.Rule {
	if rule.Ports == nil {
		rule.Ports = policy.DefaultPorts(mode, isDeny)
	}
	return rule
}

// legacyCIDRRule fills the ports of a CIDR rule built outside NewRule, keeping
// the loose legacy CIDR grammar (host bits and zones are accepted).
func legacyCIDRRule(rule policy.Rule, portItems []string, mode policy.Mode, isDeny bool) (policy.Rule, error) {
	if len(portItems) == 0 {
		return withDefaultPorts(rule, mode, isDeny), nil
	}
	for _, item := range portItems {
		pr, err := policy.ParsePortRange(item)
		if err != nil {
			return policy.Rule{}, err
		}
		rule.Ports = append(rule.Ports, pr)
	}
	return rule, nil
}

// legacyDomainPatterns maps one legacy host-list pattern to new-syntax domain
// patterns with v28 semantics: a bare name covered the host and subdomains at
// any depth, "*.x" covered subdomains at any depth with the apex excluded (the
// leading-dot form is rewritten to "**" before this runs). "**.x" itself was
// rejected in v28; the new matcher supports it, so it passes through.
func legacyDomainPatterns(target string) []string {
	switch {
	case strings.HasPrefix(target, "**."):
		return []string{target}
	case strings.HasPrefix(target, "*."):
		return []string{"**" + target[1:]}
	default:
		return []string{target, "**." + target}
	}
}

// legacyPortItems converts a legacy port spec into new-syntax port items: ""
// (portless) stays nil, "[a|b|...]" expands to its items, anything else passes
// through for ParsePortRange to validate
func legacyPortItems(spec string) ([]string, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, nil
	}
	if strings.HasPrefix(spec, "[") && strings.HasSuffix(spec, "]") {
		inner := spec[1 : len(spec)-1]
		if inner == "" {
			return nil, fmt.Errorf("empty port set %q", spec)
		}
		return strings.Split(inner, "|"), nil
	}
	return []string{spec}, nil
}

// splitLegacyEntry splits one legacy entry into target and port spec: "host:port",
// "[v6]:port", "[v6]", or a portless target
func splitLegacyEntry(entry string) (target, portSpec string, err error) {
	if strings.HasPrefix(entry, "[") {
		end := strings.IndexByte(entry, ']')
		if end < 0 {
			return "", "", fmt.Errorf("missing closing bracket in %q", entry)
		}
		target = entry[1:end]
		rest := entry[end+1:]
		if rest == "" {
			return target, "", nil
		}
		if !strings.HasPrefix(rest, ":") || rest == ":" {
			return "", "", fmt.Errorf("invalid port in %q", entry)
		}
		return target, rest[1:], nil
	}
	if strings.Count(entry, ":") == 1 {
		target, portSpec, _ = strings.Cut(entry, ":")
		if target == "" || portSpec == "" {
			return "", "", fmt.Errorf("invalid host:port %q", entry)
		}
		return target, portSpec, nil
	}
	return entry, "", nil
}
