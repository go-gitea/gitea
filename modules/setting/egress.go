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

type EgressPolicy struct {
	Mode  policy.Mode
	Allow []policy.Rule
	Deny  []policy.Rule
}

func (p *EgressPolicy) Clone() EgressPolicy {
	return EgressPolicy{
		Mode:  p.Mode,
		Allow: slices.Clone(p.Allow),
		Deny:  slices.Clone(p.Deny),
	}
}

// egressScopeFields wires each known [egress.scopes.<name>] section to its Egress field
func egressScopeFields() map[string]*EgressPolicy {
	return map[string]*EgressPolicy{
		"webhook":    &Egress.Webhook,
		"migrations": &Egress.Migrations,
	}
}

// egressScope is one [egress.scopes.<name>] section plus its own rule sections;
// sec is nil when only rule sections exist
type egressScope struct {
	sec         ConfigSection
	allow, deny []ConfigSection
}

// egressSections groups the child sections of [egress] by their role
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
			LogStartupProblem(1, log.ERROR, "[egress] unknown section %q, want [egress.allow.<name>], [egress.deny.<name>], [egress.scopes.<name>] or [egress.scopes.<name>.allow|deny.<name>]", child.Name())
		}
	}
	return out
}

// parseEgressMode validates a MODE value (fatal on garbage) and parses it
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

// policy builds the scope's effective policy: the global allow/deny base and
// MODE inherited (unresolved, so portless inherited rules resolve with the
// scope's own MODE), the scope's own MODE and rules added
func (s *egressScope) policy(def EgressPolicy) EgressPolicy {
	p := EgressPolicy{Mode: def.Mode, Allow: slices.Clone(def.Allow), Deny: slices.Clone(def.Deny)}
	if s.sec != nil {
		p.Mode = egressMode(s.sec, def.Mode)
	}
	p.Allow = append(p.Allow, loadRules(sortSectionsByName(s.allow))...)
	p.Deny = append(p.Deny, loadRules(sortSectionsByName(s.deny))...)
	fillEgressPorts(&p)
	return p
}

// loadEgressFrom reads the [egress] section, its [egress.allow.<name>]/[egress.deny.<name>]
// rules and the [egress.scopes.<name>] overrides with their own rule sections.
// Consumers without a scope fall back to the default policy.
func loadEgressFrom(rootCfg ConfigProvider) {
	children := classifyEgressSections(rootCfg.Section("egress"))

	// the default policy is kept unresolved (portless rules) as the inheritance
	// base for the scopes, Egress.Default gets its own copy resolved
	def := EgressPolicy{
		Mode:  egressMode(rootCfg.Section("egress"), policy.Lax),
		Allow: loadRules(sortSectionsByName(children.allow)),
		Deny:  loadRules(sortSectionsByName(children.deny)),
	}
	// slices.Clone gives the copy a fresh backing array, so resolving the copy's
	// ports leaves def's rules portless for the scopes to resolve with their own MODE
	Egress.Default = def.Clone()
	fillEgressPorts(&Egress.Default)

	fields := egressScopeFields()
	configured := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(children.scopes)) {
		field, ok := fields[name]
		if !ok {
			LogStartupProblem(1, log.ERROR, "[egress.scopes.%s] is not a known egress consumer (%s), the scope is ignored", name, strings.Join(slices.Sorted(maps.Keys(fields)), ", "))
			continue
		}
		*field = children.scopes[name].policy(def)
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
	warnEgressProxy(rootCfg)
}

// warnEgressProxy reports the proxy sources that put outbound requests behind a
// proxy, read from the raw config and environment because the proxy sections load
// after this one. Proxied targets are prechecked before every hand-off, but the
// proxy resolves the target name itself, so rebinding across the two resolutions
// is the proxy's responsibility.
func warnEgressProxy(rootCfg ConfigProvider) {
	var sources []string
	if ConfigSectionKeyBool(rootCfg.Section("proxy"), "PROXY_ENABLED", false) {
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
		return
	}
	LogStartupProblem(1, log.WARN, "egress: outbound requests go through a proxy (%s): targets are prechecked before every hand-off, but the proxy resolves the target name itself, so DNS rebinding between the two resolutions is the proxy's responsibility", strings.Join(sources, ", "))
}

// warnDeadAllowRules reports allow rules that can never match. A branch without
// entries is dead; a CIDRS branch lying entirely in the reserved floor is denied
// before the allow gate; a DOMAINS branch is dead in lax mode without a pin
// (public targets pass anyway, restricted ones need IP-level coverage) and with
// a pin lying entirely in the reserved floor (unsatisfiable for the same reason
// as the CIDRS floor). warned dedupes by rule content, so an inherited rule
// shared between the default policy and its scopes warns once, while distinct
// entries of one legacy list (which share a name) each warn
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

// fillEgressPorts fills the ports of the portless rules of one policy: every
// port for deny rules, the mode default for allow rules
func fillEgressPorts(p *EgressPolicy) {
	for i := range p.Allow {
		if len(p.Allow[i].Ports) == 0 {
			p.Allow[i].Ports = policy.DefaultPorts(p.Mode, false)
		}
	}
	for i := range p.Deny {
		if len(p.Deny[i].Ports) == 0 {
			p.Deny[i].Ports = policy.DefaultPorts(p.Mode, true)
		}
	}
}

// loadRules parses rule sections ([egress.allow.<name>]/[egress.deny.<name>]).
// The [egress] section is new config, so invalid rules stop the startup — unlike
// the legacy host lists, which only fatal on block entries. All invalid rules are
// reported first, so one startup shows every broken rule, not just the first.
func loadRules(sections []ConfigSection) []policy.Rule {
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
		if len(rule.ResolveCIDRs) > 0 && isDenySection(section.Name()) {
			LogStartupProblem(1, log.WARN, "[%s] RESOLVE_CIDRS is ignored on deny rules: a DOMAINS match denies regardless of where the name resolves", section.Name())
		}

		rules = append(rules, rule)
	}
	if invalid > 0 {
		log.Fatal("%d invalid [egress] rule(s), fix them so the configured policy applies", invalid)
	}
	return rules
}

// isDenySection reports whether a rule section name carries a deny component:
// [egress.deny.<name>] and [egress.scopes.<scope>.deny.<name>], but not a scope
// or rule merely named "deny".
func isDenySection(sectionName string) bool {
	parts := strings.Split(strings.TrimPrefix(sectionName, "egress."), ".")
	return len(parts) >= 2 && parts[len(parts)-2] == "deny"
}
