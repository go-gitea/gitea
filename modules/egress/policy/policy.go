// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package policy

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

type Mode uint8

const (
	// Lax mode allows public and unresolved targets by default, restricted ones need an allow entry
	Lax Mode = iota
	// Strict mode requires every target to match an allow entry
	Strict
)

// ParseMode converts a MODE setting string to a Mode, anything but "strict" is lax
func ParseMode(mode string) Mode {
	if mode == "strict" {
		return Strict
	}
	return Lax
}

// ErrDenied wraps a policy rejection, so callers can tell it from a network failure.
var ErrDenied = errors.New("denied by egress policy")

type Policy struct {
	usage              string
	mode               Mode
	allow              AllowList
	block              BlockList
	allowKey, blockKey string // the settings the lists were read from, named in rejections
	preresolve         bool
	proxyFunc          func(*http.Request) (*url.URL, error)
	lookupIP           func(ctx context.Context, host string) ([]net.IP, error) // stub for tests
}

type Option func(*Policy)

// WithAllowRules sets the allow list from rules, key names the config in rejections
func WithAllowRules(rules []Rule, key string) Option {
	return func(p *Policy) {
		p.allow, p.allowKey = AllowList{rules: normalizeRules(rules, p.mode, false)}, key
	}
}

// WithBlockRules sets the block list from rules, key names the config in rejections
func WithBlockRules(rules []Rule, key string) Option {
	return func(p *Policy) {
		p.block, p.blockKey = BlockList{rules: normalizeRules(rules, p.mode, true)}, key
	}
}

// normalizeRules clones rules and fills ports of portless ones with the mode default.
// Rules from the setting layer are already resolved by fillEgressPorts.
func normalizeRules(rules []Rule, mode Mode, isDeny bool) []Rule {
	rules = slices.Clone(rules)
	for i := range rules {
		if len(rules[i].Ports) == 0 { // portless: nil or empty both mean "no PORTS given"
			rules[i].Ports = DefaultPorts(mode, isDeny)
		}
	}
	return rules
}

func WithProxy(proxyFunc func(*http.Request) (*url.URL, error)) Option {
	return func(p *Policy) {
		p.proxyFunc = proxyFunc
	}
}

// WithPreresolve sets whether hostnames are resolved before screening. When false
// hostnames are screened by name only: direct dials are still enforced at connect
// time, proxied targets lose CIDRS and RESOLVE_CIDRS coverage, and allow rules
// carrying a RESOLVE_CIDRS pin deny their names.
func WithPreresolve(enabled bool) Option {
	return func(p *Policy) {
		p.preresolve = enabled
	}
}

// resolveIP is the production resolver behind Policy.lookupIP, honoring the context.
func resolveIP(ctx context.Context, host string) ([]net.IP, error) {
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

// NewPolicy compiles a policy enforced on every outbound dial, usage names the caller in rejections.
// The mode sets the policy posture and the default ports of portless allow entries.
func NewPolicy(usage string, mode Mode, opts ...Option) *Policy {
	p := &Policy{usage: usage, mode: mode, lookupIP: resolveIP, preresolve: true} // the zero lists are valid and behave as empty ones
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// proxyPorts maps the proxy schemes net/http speaks to their default ports, it speaks HTTP to any other
var proxyPorts = map[string]string{"http": "80", "https": "443", "socks5": "1080", "socks5h": "1080"}

// targetPorts maps target schemes to their default dial port, http and anything else dials 80
var targetPorts = map[string]uint16{"https": 443, "git": 9418, "ssh": 22} // git speaks its own protocol on 9418

// dialPort resolves the port a target URL is dialed on, empty port means the scheme default
func dialPort(u *url.URL) uint16 {
	if port, err := strconv.ParseUint(u.Port(), 10, 16); err == nil && port != 0 {
		return uint16(port)
	}
	return cmp.Or(targetPorts[u.Scheme], 80)
}

// ProxyDialAddr returns the address the transport dials for proxy URL u
func ProxyDialAddr(u *url.URL) string {
	return net.JoinHostPort(u.Hostname(), cmp.Or(u.Port(), proxyPorts[u.Scheme]))
}

func (p *Policy) checkAddr(host string, ip netip.AddrPort) error {
	host = normalizeHost(host) // one canonical form for the lists and every denial message
	addr := ip.Addr()
	if addr.Zone() != "" {
		// A zone only selects the interface for link-local dials; strip it for
		// classification. Zoned link-local stays hard-denied either way.
		if addr.IsLinkLocalUnicast() {
			return fmt.Errorf("%w: %s can not call reserved addresses, deny '%s'", ErrDenied, p.usage, renderTarget(host, ip))
		}
		ip = netip.AddrPortFrom(addr.WithZone(""), ip.Port())
	}
	raw := ip
	ip = netip.AddrPortFrom(unmap(ip.Addr()), ip.Port())
	class := classifyAddr(ip.Addr())
	if class == classReserved {
		return fmt.Errorf("%w: %s can not call reserved addresses, deny '%s'", ErrDenied, p.usage, renderTarget(host, ip))
	}
	if err := p.gate(host, raw, ip, class); err != nil {
		return fmt.Errorf("%w: %w", ErrDenied, err) // the only wrap point, every refusal flows through checkAddr
	}
	return nil
}

// gate enforces the deny list (also on the raw pre-decode address for NAT64)
// then the allow list; lax mode exempts public targets.
func (p *Policy) gate(host string, raw, ip netip.AddrPort, class addrClass) error {
	if r := cmp.Or(p.block.match(host, ip), p.block.match("", raw)); r != nil {
		return fmt.Errorf("%s can not call blocked HTTP servers%s, deny '%s', matched by rule %q", p.usage, settingHint(p.blockKey), renderTarget(host, ip), r.Name)
	}
	if p.mode == Lax && class == classPublic {
		return nil
	}
	if err := p.allow.check(host, ip, class); err != nil {
		if p.mode == Strict {
			return fmt.Errorf("%s can only call allowed HTTP servers%s, deny '%s': %w", p.usage, settingHint(p.allowKey), renderTarget(host, ip), err)
		}
		// lax reaches the allow gate only for non-public targets, which need an IP-level entry
		return fmt.Errorf("%s needs an explicit IP allow entry (%s), deny '%s': %w", p.usage, restrictedHint(ip.Addr()), renderTarget(host, ip), err)
	}
	return nil
}

func renderTarget(host string, ip netip.AddrPort) string {
	if !ip.Addr().IsValid() {
		return host
	}
	if host == "" {
		return ip.String()
	}
	return fmt.Sprintf("%s(%s)", host, ip)
}

// settingHint renders the "(check your X setting)" pointer for denial messages, empty when no key was given
func settingHint(key string) string {
	if key == "" {
		return ""
	}
	return fmt.Sprintf(" (check your %s setting)", key)
}

// targetHost returns u's host IDNA-mapped as net/http hands it to a proxy.
func (p *Policy) targetHost(u *url.URL) (string, error) {
	host := u.Hostname()
	if strings.ContainsFunc(host, func(r rune) bool { return r >= utf8.RuneSelf }) {
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil {
			return "", fmt.Errorf("%w: %s can not call the invalid host %q: %w", ErrDenied, p.usage, host, err)
		}
		host = ascii
	}
	if _, err := netip.ParseAddr(host); err != nil && numericHost(host) {
		return "", fmt.Errorf("%w: %s can not call the malformed IP address %q", ErrDenied, p.usage, host)
	}
	return host, nil
}

// CheckHost pre-screens a target URL whose host name may be unresolved or an IP literal.
func (p *Policy) CheckHost(u *url.URL) error {
	host, err := p.targetHost(u)
	if err != nil {
		return err
	}
	port := dialPort(u)
	ip, err := netip.ParseAddr(host)
	addrPort := netip.AddrPortFrom(ip, port)
	if err == nil {
		return p.checkAddr("", addrPort)
	}
	return p.checkAddr(host, addrPort) // invalid ip doesn't match anything
}

// lookupTimeout keeps an unresponsive resolver from using up the request's own timeout, webhooks have 5s by default
const lookupTimeout = 2 * time.Second

// CheckHostIPs resolves the host, one passing address suffices as the dialer checks each and falls back to the next.
func (p *Policy) CheckHostIPs(ctx context.Context, u *url.URL) error {
	return p.resolveAndCheck(ctx, u, false)
}

// CheckProxiedHostIPs resolves the host and requires every address to pass, as the proxy may pick any.
func (p *Policy) CheckProxiedHostIPs(ctx context.Context, u *url.URL) error {
	return p.resolveAndCheck(ctx, u, true)
}

func (p *Policy) resolveAndCheck(ctx context.Context, u *url.URL, needAll bool) error {
	host, err := p.targetHost(u)
	if err != nil {
		return err
	}
	if !p.preresolve {
		return p.CheckHost(u)
	}
	// hosts behind a proxy may have no DNS resolver, the name-only CheckHost screen still applies
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	ips, _ := p.lookupIP(ctx, host)
	return p.checkHostIPs(u, ips, needAll)
}

func (p *Policy) checkHostIPs(u *url.URL, ips []net.IP, needAll bool) error {
	if len(ips) == 0 {
		return p.CheckHost(u)
	}
	host, err := p.targetHost(u)
	if err != nil {
		return err
	}
	port := dialPort(u)
	for _, ip := range ips {
		addr, _ := netip.AddrFromSlice(ip)
		err = p.checkAddr(host, netip.AddrPortFrom(addr, port))
		if denied := err != nil; denied == needAll {
			return err // the first denial or the first pass decides
		}
	}
	return err
}

// NewDialContext returns a dial function that checks the resolved address at connect time, so DNS rebinding can't bypass it.
func (p *Policy) NewDialContext() func(ctx context.Context, network, addr string) (net.Conn, error) {
	return p.dialContext
}

// dialContext checks the resolved address at connect time, unless the request
// context annotates this dial as the exempted proxy dial of the selecting request.
func (p *Policy) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	sel, _ := ctx.Value(proxyContextKey{}).(proxySelection)
	if sel.addr != addr {
		host, _, err := net.SplitHostPort(addr) // the requested host, also on redirects where the request's Host is empty
		if err != nil {
			return nil, err
		}
		if ip, err := netip.ParseAddr(host); err == nil && ip.IsUnspecified() { // Windows dials wildcard addresses as loopback, so Control never sees them
			return nil, p.checkAddr("", netip.AddrPortFrom(ip, 0))
		}
		dialer.Control = func(_, ipAddr string, _ syscall.RawConn) error {
			addrPort, err := netip.ParseAddrPort(ipAddr)
			if err != nil {
				return fmt.Errorf("%w: %s can only call HTTP servers via TCP, deny '%s(%s)': %w", ErrDenied, p.usage, host, ipAddr, err)
			}
			if err := p.checkAddr(host, addrPort); err != nil {
				return err // checkAddr already wraps the refusal with ErrDenied
			}
			return nil
		}
	}
	return dialer.DialContext(ctx, network, addr)
}

func (p *Policy) Proxy(req *http.Request) (proxyURL *url.URL, err error) {
	if p.proxyFunc != nil {
		proxyURL, err = p.proxyFunc(req)
	}
	if proxyURL != nil {
		if _, ok := proxyPorts[proxyURL.Scheme]; !ok {
			return nil, fmt.Errorf("unsupported proxy scheme %q, use http, https, socks5 or socks5h", proxyURL.Scheme)
		}
	}
	return proxyURL, err
}

type proxyContextKey struct{}

type proxySelection struct {
	url  *url.URL
	addr string
}

func (p *Policy) proxyFromContext(req *http.Request) (*url.URL, error) {
	sel, _ := req.Context().Value(proxyContextKey{}).(proxySelection)
	return sel.url, nil
}

// transport prechecks proxied targets (a proxy resolves the target itself) and is
// unexported so callers can't swap out Proxy/DialContext to drop the checks.
type transport struct {
	policy *Policy
	next   http.RoundTripper // the secured inner transport, swappable in tests
}

// RoundTrip prechecks proxied targets and annotates the request with the selected
// proxy. Direct requests are enforced by the dial-time check.
func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	proxyURL, err := t.policy.Proxy(req)
	if err != nil {
		closeBody(req)
		return nil, err
	}
	if proxyURL != nil {
		// hosts behind a proxy may have no DNS resolver: CheckProxiedHostIPs falls back
		// to the name-only CheckHost screen when resolution fails
		if err = t.policy.CheckProxiedHostIPs(req.Context(), req.URL); err != nil {
			closeBody(req)
			return nil, err
		}
		req = req.WithContext(context.WithValue(req.Context(), proxyContextKey{}, proxySelection{url: proxyURL, addr: ProxyDialAddr(proxyURL)}))
	}
	return t.next.RoundTrip(req)
}

// closeBody closes the request body, a RoundTripper has to do so also on errors
func closeBody(req *http.Request) {
	if req.Body != nil {
		_ = req.Body.Close()
	}
}

// DefaultHTTPTransport returns the base transport callers adjust and hand to
// WrapTransport. The defaults mirror http.DefaultTransport.
func DefaultHTTPTransport() *http.Transport {
	return &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// WrapTransport returns a RoundTripper enforcing the policy on requests
func (p *Policy) WrapTransport(t *http.Transport) http.RoundTripper {
	clone := t.Clone()
	clone.Proxy = p.proxyFromContext
	clone.DialContext = p.dialContext
	return &transport{policy: p, next: clone}
}
