// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"gitea.dev/modules/egress/policy"
	"gitea.dev/modules/log"
)

var Egress = struct {
	Default    EgressPolicy
	Webhook    EgressPolicy
	Migrations EgressPolicy
}{}

// EgressPreresolve reads [egress] PRERESOLVE. A lone PRERESOLVE key does not count
// as [egress] being defined (egressSectionDefined), so legacy installs can set it.
var EgressPreresolve = true

type EgressPolicy struct {
	Mode  policy.Mode
	Allow []policy.Rule
	Deny  []policy.Rule
	// the config keys the lists were read from, named in denial messages
	AllowKey string
	DenyKey  string
}

func (p *EgressPolicy) Clone() EgressPolicy {
	return EgressPolicy{
		Mode:     p.Mode,
		Allow:    slices.Clone(p.Allow),
		Deny:     slices.Clone(p.Deny),
		AllowKey: p.AllowKey,
		DenyKey:  p.DenyKey,
	}
}

func egressScopeFields() map[string]*EgressPolicy {
	return map[string]*EgressPolicy{
		"webhook":    &Egress.Webhook,
		"migrations": &Egress.Migrations,
	}
}

type egressScope struct {
	sec         ConfigSection
	allow, deny []ConfigSection
}

type egressSections struct {
	allow, deny []ConfigSection
	scopes      map[string]*egressScope
}

func classifyEgressSections(sec ConfigSection) egressSections {
	out := egressSections{scopes: map[string]*egressScope{}}
	scope := func(name string) *egressScope {
		if out.scopes[name] == nil {
			out.scopes[name] = &egressScope{}
		}
		return out.scopes[name]
	}
	for _, child := range sec.ChildSections() {
		name, _ := strings.CutPrefix(child.Name(), "egress.")
		parts := strings.Split(name, ".")
		switch {
		case len(parts) == 2 && parts[0] == "allow":
			out.allow = append(out.allow, child)
		case len(parts) == 2 && parts[0] == "deny":
			out.deny = append(out.deny, child)
		case len(parts) == 2 && parts[0] == "scopes":
			scope(parts[1]).sec = child
		case len(parts) == 4 && parts[0] == "scopes" && parts[2] == "allow":
			s := scope(parts[1])
			s.allow = append(s.allow, child)
		case len(parts) == 4 && parts[0] == "scopes" && parts[2] == "deny":
			s := scope(parts[1])
			s.deny = append(s.deny, child)
		default:
			log.Fatal("[egress] unknown section %q, rule names must not contain a dot, want [egress.allow.<name>], [egress.deny.<name>], [egress.scopes.<name>] or [egress.scopes.<name>.allow|deny.<name>]", child.Name())
		}
	}
	return out
}

// parseEgressMode parses MODE, fatal on garbage
func parseEgressMode(m string) policy.Mode {
	return policy.ParseMode(normalizePolicyMode(m))
}

// egressMode reads the MODE of one section, own key only, defaulting to def
func egressMode(sec ConfigSection, def policy.Mode) policy.Mode {
	if m := ConfigSectionKeyString(sec, "MODE"); m != "" {
		return parseEgressMode(m)
	}
	return def
}

func sortSectionsByName(secs []ConfigSection) []ConfigSection {
	slices.SortFunc(secs, func(a, b ConfigSection) int { return strings.Compare(a.Name(), b.Name()) })
	return secs
}

func (s *egressScope) policy(def EgressPolicy) EgressPolicy {
	p := EgressPolicy{Mode: def.Mode, Allow: slices.Clone(def.Allow), Deny: slices.Clone(def.Deny)}
	if s.sec != nil {
		p.Mode = egressMode(s.sec, def.Mode)
	}
	p.Allow = append(p.Allow, loadRules(sortSectionsByName(s.allow), false)...)
	p.Deny = append(p.Deny, loadRules(sortSectionsByName(s.deny), true)...)
	return p
}

// loadEgressFrom reads [egress] and its rule sections; consumers without a scope fall back to the default policy
func loadEgressFrom(rootCfg ConfigProvider) {
	opts := struct {
		// Outgoing request policy for webhooks, migrations and OAuth2 clients.
		// Deny rules are a global floor checked before any allow; allow rules are a global base
		// that scope rules add to.
		// Mode: "lax" allows public targets, requires non-public ones to be allowed;
		// "strict" requires an explicit allow of every target.
		Mode string

		// Resolve hostnames before screening them. Set to false when the local resolver is
		// unresponsive: hostnames are then screened by name only (DOMAINS rules), CIDRS and
		// RESOLVE_CIDRS apply only to IP literals, and direct dials are still checked at
		// connect time. Allow rules with a RESOLVE_CIDRS pin deny their names.
		Preresolve bool
	}{"lax", true}
	mustMapSetting(rootCfg, "egress", &opts)
	EgressPreresolve = opts.Preresolve
	children := classifyEgressSections(rootCfg.Section("egress"))

	def := EgressPolicy{
		Mode:     parseEgressMode(opts.Mode),
		Allow:    loadRules(sortSectionsByName(children.allow), false),
		Deny:     loadRules(sortSectionsByName(children.deny), true),
		AllowKey: "egress.allow",
		DenyKey:  "egress.deny",
	}
	Egress.Default = def

	fields := egressScopeFields()
	configured := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(children.scopes)) {
		field, ok := fields[name]
		if !ok {
			log.Fatal("[egress.scopes.%s] is not a known egress consumer (%s)", name, strings.Join(slices.Sorted(maps.Keys(fields)), ", "))
		}
		*field = children.scopes[name].policy(def)
		field.AllowKey = "egress.scopes." + name + ".allow"
		field.DenyKey = "egress.scopes." + name + ".deny"
		configured[name] = true
	}
	for name, field := range fields {
		if !configured[name] {
			*field = Egress.Default
		}
	}
	loadEgressLegacyFrom(rootCfg)

	// after the legacy mapping, so legacy rules get the same warnings
	warned := map[string]bool{}
	warnDeadAllowRules("egress", Egress.Default, warned)
	for name, field := range fields {
		warnDeadAllowRules("egress.scopes."+name, *field, warned)
	}
	if warning := egressProxyWarning(rootCfg); warning != "" {
		log.Info("%s", warning)
	}
}

// egressProxyWarning returns the proxy caveat, read from raw config since proxy
// sections load later; empty when no proxy is configured. Logged, not a startup
// problem: a proxy is a legitimate setup.
func egressProxyWarning(rootCfg ConfigProvider) string {
	var sources []string
	if rootCfg.Section("proxy").Key("PROXY_ENABLED").MustBool() {
		sources = append(sources, "[proxy] PROXY_ENABLED")
	}
	if ConfigSectionKeyString(rootCfg.Section("webhook"), "PROXY_URL") != "" {
		sources = append(sources, "[webhook] PROXY_URL")
	}
	for _, key := range rootCfg.Section("git.config").Keys() {
		if strings.ToLower(key.Name()) == "http.proxy" && key.String() != "" {
			sources = append(sources, "[git.config] http.proxy")
		}
	}
	for _, env := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		if os.Getenv(env) != "" {
			sources = append(sources, env)
		}
	}
	if len(sources) == 0 {
		return ""
	}
	return fmt.Sprintf("egress: outbound requests go through a proxy (%s): targets are prechecked before every hand-off, but the proxy resolves the target name itself, so DNS rebinding between the two resolutions is the proxy's responsibility", strings.Join(sources, ", "))
}

// warnDeadAllowRules reports allow rules that can never match: empty branches,
// reserved-floor CIDRS/pins, or DOMAINS-only rules in lax mode without a pin.
func warnDeadAllowRules(section string, p EgressPolicy, warned map[string]bool) {
	for _, rule := range p.Allow {
		cidrsDead := len(rule.CIDRs) == 0 || policy.AllReserved(rule.CIDRs)
		domainsDead := len(rule.Domains) == 0 ||
			(len(rule.ResolveCIDRs) > 0 && policy.AllReserved(rule.ResolveCIDRs)) ||
			(p.Mode == policy.Lax && len(rule.ResolveCIDRs) == 0)
		if !cidrsDead || !domainsDead {
			continue
		}
		var dead string
		switch {
		case p.Mode == policy.Lax && len(rule.Domains) > 0 && len(rule.CIDRs) == 0 && len(rule.ResolveCIDRs) == 0:
			dead = "has only DOMAINS and never matches in lax mode, use CIDRS or RESOLVE_CIDRS"
		case len(rule.Domains) == 0:
			dead = "has only reserved-floor CIDRS and never matches"
		case len(rule.ResolveCIDRs) > 0:
			dead = "has only reserved-floor RESOLVE_CIDRS and never matches"
		default:
			dead = "never matches in lax mode: a DOMAINS entry alone never allows and the CIDRS lie in the reserved floor"
		}
		key := rule.Name + "|" + fmt.Sprint(rule.Domains, rule.CIDRs, rule.ResolveCIDRs, rule.Ports)
		if warned[key] {
			continue
		}
		warned[key] = true
		// legacy entries all share the list's name, so name the entries themselves
		LogStartupProblem(1, log.WARN, "[%s] allow rule %q %s: %s", section, rule.Name, dead, rule)
	}
}

// loadRules parses named egress rule sections under allow or deny lists
func loadRules(sections []ConfigSection, isDeny bool) []policy.Rule {
	rules := make([]policy.Rule, 0, len(sections))
	invalid := 0
	for _, section := range sections {
		_, name, _ := strings.CutLast(section.Name(), ".")
		// own keys only: Key() would also see the parent sections' keys
		ownStrings := func(key string) []string {
			if k := ConfigSectionKey(section, key); k != nil {
				return k.Strings(",")
			}
			return nil
		}
		rule, err := policy.NewRule(policy.RuleSpec{
			Name:         name,
			Domains:      ownStrings("DOMAINS"),
			CIDRs:        ownStrings("CIDRS"),
			ResolveCIDRs: ownStrings("RESOLVE_CIDRS"),
			Ports:        ownStrings("PORTS"),
		})
		if err != nil {
			LogStartupProblem(1, log.ERROR, "[%s] invalid rule: %v", section.Name(), err)
			invalid++
			continue
		}
		if len(rule.ResolveCIDRs) > 0 && isDeny {
			LogStartupProblem(1, log.WARN, "[%s] RESOLVE_CIDRS is ignored on deny rules: a DOMAINS match denies regardless of where the name resolves", section.Name())
		}

		rules = append(rules, rule)
	}
	if invalid > 0 {
		log.Fatal("%d invalid [egress] rule(s), fix them so the configured policy applies", invalid)
	}
	return rules
}
