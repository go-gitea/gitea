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

func egressSectionDefined(rootCfg ConfigProvider) bool {
	sec, err := rootCfg.GetSection("egress")
	if err != nil {
		return false
	}
	return ConfigSectionKey(sec, "MODE") != nil || len(sec.ChildSections()) > 0
}

var legacyEgressKeys = []struct{ section, key, replacement string }{
	{"security", "EGRESS_MODE", "[egress] MODE"},
	{"security", "ALLOWED_HOST_LIST", "[egress.allow.<name>] DOMAINS"},
	{"webhook", "ALLOWED_HOST_LIST", "[egress.scopes.webhook.allow.<name>] DOMAINS"},
	{"migrations", "EGRESS_MODE", "[egress.scopes.migrations] MODE"},
	{"migrations", "ALLOWED_HOST_LIST", "[egress.scopes.migrations.allow.<name>] DOMAINS"},
	{"migrations", "BLOCKED_HOST_LIST", "[egress.scopes.migrations.deny.<name>] DOMAINS"},
}

// legacyFallbackKeys are deprecated [migrations] keys v28.5.0 honored as fallbacks;
// they map the same way here and warn as deprecated.
var legacyFallbackKeys = []struct{ key, replacement string }{
	{"ALLOWED_DOMAINS", "[egress.scopes.migrations.allow.<name>] DOMAINS"},
	{"BLOCKED_DOMAINS", "[egress.scopes.migrations.deny.<name>] DOMAINS"},
	{"ALLOW_LOCALNETWORKS", "[egress.scopes.migrations.allow.<name>] CIDRS = private, loopback"},
}

// loadEgressLegacyFrom maps pre-[egress] host lists into rules when no [egress]
// section is defined; one entry becomes one rule so embedded ports survive.
func loadEgressLegacyFrom(rootCfg ConfigProvider) {
	if egressSectionDefined(rootCfg) {
		var conflicts []string
		for _, k := range legacyEgressKeys {
			if ConfigSectionKeyString(rootCfg.Section(k.section), k.key) != "" {
				conflicts = append(conflicts, fmt.Sprintf("[%s] %s (use %s)", k.section, k.key, k.replacement))
			}
		}
		for _, k := range legacyFallbackKeys {
			if ConfigSectionKeyString(rootCfg.Section("migrations"), k.key) != "" {
				conflicts = append(conflicts, fmt.Sprintf("[migrations] %s (use %s)", k.key, k.replacement))
			}
		}
		// a silently dropped deny list or strict mode fails open, so the mix stops the startup
		if len(conflicts) > 0 {
			log.Fatal("legacy egress keys can not be combined with [egress]: %s; remove the legacy keys or the [egress] section", strings.Join(conflicts, ", "))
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

	def := Egress.Default
	if secMode != "" {
		def.Mode = parseEgressMode(secMode)
	}
	// the new-config loader already ran, so overwrite its keys with the legacy sources
	def.AllowKey = ""
	def.DenyKey = "" // the legacy [security] section has no deny list
	if secAllow != "" {
		def.AllowKey = "security.ALLOWED_HOST_LIST"
		def.Allow = append(def.Allow, legacyEgressRules(def.AllowKey, secAllow, def.Mode, false)...)
	}
	Egress.Default = def

	if hookAllow != "" {
		Egress.Webhook = EgressPolicy{
			Mode:     def.Mode,
			Allow:    legacyEgressRules("webhook.ALLOWED_HOST_LIST", hookAllow, def.Mode, false),
			AllowKey: "webhook.ALLOWED_HOST_LIST",
		}
	} else {
		Egress.Webhook = def.Clone() // an unset [webhook] list already fell back to [security]
	}

	// v28.5.0 took the migrations mode only from [migrations] EGRESS_MODE and never
	// inherited [security], unlike webhooks.
	mode := policy.Lax
	if migMode != "" {
		mode = parseEgressMode(migMode)
	}

	// the v28.5.0 fallbacks, honored only while the replacement key is unset
	allowRules := []policy.Rule{}
	var allowKey string
	if migAllow != "" {
		allowKey = "migrations.ALLOWED_HOST_LIST"
		allowRules = legacyEgressRules(allowKey, migAllow, mode, false)
	} else {
		var origins []string
		if domains := ConfigSectionKeyString(migSec, "ALLOWED_DOMAINS"); domains != "" {
			var hosts []string
			for entry := range strings.SplitSeq(domains, ",") {
				if entry = strings.TrimSpace(entry); entry != "" {
					hosts = append(hosts, entry+":*") // v28.5.0 allowed ALLOWED_DOMAINS hosts on any port
				}
			}
			if len(hosts) > 0 {
				origins = append(origins, "migrations.ALLOWED_DOMAINS")
				if ConfigSectionKey(migSec, "EGRESS_MODE") == nil {
					mode = policy.Strict // v28.5.0 forced strict: ALLOWED_DOMAINS allowed only its hosts
				}
				allowRules = append(allowRules, legacyEgressRules("migrations.ALLOWED_DOMAINS", strings.Join(hosts, ","), mode, false)...)
			}
		}
		if ConfigSectionKeyBool(migSec, "ALLOW_LOCALNETWORKS", false) {
			origins = append(origins, "migrations.ALLOW_LOCALNETWORKS")
			allowRules = append(allowRules, legacyEgressRules("migrations.ALLOW_LOCALNETWORKS", "private:*,loopback:*", mode, false)...)
		}
		allowKey = strings.Join(origins, ", ")
	}

	denyKey := ""
	if migBlock != "" {
		denyKey = "migrations.BLOCKED_HOST_LIST"
	} else if migBlock = ConfigSectionKeyString(migSec, "BLOCKED_DOMAINS"); migBlock != "" {
		denyKey = "migrations.BLOCKED_DOMAINS"
	}
	denyRules := []policy.Rule{}
	if denyKey != "" {
		denyRules = legacyEgressRules(denyKey, migBlock, mode, true)
	}

	Egress.Migrations = EgressPolicy{
		Mode:     mode,
		Allow:    allowRules,
		Deny:     denyRules,
		AllowKey: allowKey,
		DenyKey:  denyKey,
	}
}

// legacyEgressRules converts one legacy host list into rules, one entry per rule.
// An invalid entry is fatal on deny lists, reported and skipped on allow lists.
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

// legacyEntryRule parses one legacy entry into a rule: embedded ports survive,
// portless entries get the mode default.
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
	if addr, err := netip.ParseAddr(target); err == nil {
		if addr.Zone() != "" {
			return policy.Rule{}, fmt.Errorf("invalid address %q: address zone is not dialable", target)
		}
		target = netip.PrefixFrom(addr, addr.BitLen()).String()
	}
	_, prefixErr := netip.ParsePrefix(target)
	if prefixErr == nil || target == policy.AliasPrivate || target == policy.AliasLoopback {
		rule, err := policy.NewRule(policy.RuleSpec{CIDRs: []string{target}, Ports: portItems})
		if err != nil {
			return policy.Rule{}, err
		}
		return withDefaultPorts(rule, mode, isDeny), nil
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

// legacyDomainPatterns maps legacy patterns to new-syntax with v28 semantics:
// a bare name covers the host and all subdomains, "*.x" covers subdomains only.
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

// legacyPortItems converts a legacy port spec: "" stays nil, "[a|b|...]" expands
// to its items, anything else passes through for ParsePortRange to validate.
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
