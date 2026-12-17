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
	"sync"
	"syscall"
	"time"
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
	proxyFunc          func(*http.Request) (*url.URL, error)
	proxyAddrs         sync.Map // dial addresses proxyFunc returned, the operator's proxies are exempt from the lists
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

// normalizeRules clones the rules and fills the ports of portless ones with the mode
// default; rules from the setting layer are already resolved by fillEgressPorts, this
// is the fallback for programmatically built rules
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

// WithProxyTargetCheck wraps the proxy selector so that selecting fixedProxy also
// pre-screens the request target by name — for a proxy that resolves the target
// itself, where the dial-time check only ever sees the proxy. Apply after WithProxy.
func WithProxyTargetCheck(fixedProxy *url.URL) Option {
	return func(p *Policy) {
		next := p.proxyFunc
		if next == nil {
			next = func(*http.Request) (*url.URL, error) { return nil, nil }
		}
		p.proxyFunc = func(req *http.Request) (*url.URL, error) {
			u, err := next(req)
			if err == nil && u != nil && u.String() == fixedProxy.String() { // by value: a selector may return an equal copy
				err = p.CheckHost(req.URL)
			}
			return u, err
		}
	}
}

// NewPolicy compiles a policy enforced on every outbound dial, usage names the caller in rejections.
// The mode sets the policy posture and the default ports of portless allow entries.
func NewPolicy(usage string, mode Mode, opts ...Option) *Policy {
	p := &Policy{usage: usage, mode: mode} // the zero lists are valid and behave as empty ones
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// proxyPorts maps the proxy schemes net/http speaks to their default ports, it speaks HTTP to any other
var proxyPorts = map[string]string{"http": "80", "https": "443", "socks5": "1080", "socks5h": "1080"}

// targetPorts maps target schemes to their default dial port, http and anything else dials 80
var targetPorts = map[string]uint16{"https": 443, "git": 9418} // git speaks its own protocol on 9418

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
		// Prefix floors and the NAT64 decode never match zoned addresses, and a
		// zone only selects the interface for link-local dials: strip it for
		// classification. Zoned link-local stays hard-denied either way —
		// allow rules can not scope a zone to one interface.
		if addr.IsLinkLocalUnicast() {
			return fmt.Errorf("%w: %s can not call reserved addresses, deny '%s'", ErrDenied, p.usage, renderTarget(host, ip))
		}
		ip = netip.AddrPortFrom(addr.WithZone(""), ip.Port())
	}
	ip = netip.AddrPortFrom(unmap(ip.Addr()), ip.Port())
	class := classifyAddr(ip.Addr())
	if class == classReserved {
		return fmt.Errorf("%w: %s can not call reserved addresses, deny '%s'", ErrDenied, p.usage, renderTarget(host, ip))
	}
	if err := p.gate(host, ip, class); err != nil {
		return fmt.Errorf("%w: %w", ErrDenied, err) // the only wrap point, every refusal flows through checkAddr
	}
	return nil
}

// gate enforces the deny list, then the allow list, lax mode exempts public and unresolved targets, the dial-time check classifies the resolved address
func (p *Policy) gate(host string, ip netip.AddrPort, class addrClass) error {
	if r := p.block.match(host, ip); r != nil {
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

// renderTarget renders the checked target for denial messages: "host(ip:port)",
// a bare "ip:port" for an IP literal (empty host), a bare host for an unresolved name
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

// CheckHost pre-screens a target URL whose host name may be unresolved or an IP literal.
func (p *Policy) CheckHost(u *url.URL) error {
	host, port := u.Hostname(), dialPort(u)
	ip, err := netip.ParseAddr(host)
	addrPort := netip.AddrPortFrom(ip, port)
	if err == nil {
		return p.checkAddr("", addrPort)
	}
	return p.checkAddr(host, addrPort) // invalid ip doesn't match anything
}

// CheckHostIPs reports whether u's host may be called, it resolves the host and every address must pass as the dialer may pick any.
// TODO: resolve with a context timeout — a hung resolver currently stalls the caller (the migration submission).
func (p *Policy) CheckHostIPs(u *url.URL) error {
	// hosts behind a proxy may have no DNS resolver, the name-only CheckHost screen still applies
	ips, _ := net.LookupIP(u.Hostname())
	return p.checkHostIPs(u, ips)
}

func (p *Policy) checkHostIPs(u *url.URL, ips []net.IP) error {
	if len(ips) == 0 {
		return p.CheckHost(u)
	}
	host, port := u.Hostname(), dialPort(u)
	for _, ip := range ips {
		addr, _ := netip.AddrFromSlice(ip)
		addrPort := netip.AddrPortFrom(addr, port)
		if err := p.checkAddr(host, addrPort); err != nil {
			return err
		}
	}
	return nil
}

// NewDialContext returns a dial function that checks the resolved address at connect time, so DNS rebinding can't bypass it.
func (p *Policy) NewDialContext() func(ctx context.Context, network, addr string) (net.Conn, error) {
	return p.dialContext(false)
}

// dialContext can let through the proxies the selector returned, for a transport dialing proxies and targets alike
func (p *Policy) dialContext(allowProxies bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialer := net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
		if _, isProxy := p.proxyAddrs.Load(addr); !allowProxies || !isProxy {
			host, _, err := net.SplitHostPort(addr) // the requested host, also on redirects where the request's Host is empty
			if err != nil {
				return nil, err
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
}

// Proxy selects the proxy for req and lets the dialer reach it.
func (p *Policy) Proxy(req *http.Request) (proxyURL *url.URL, err error) {
	if p.proxyFunc != nil {
		proxyURL, err = p.proxyFunc(req)
	}
	if proxyURL != nil {
		if _, ok := proxyPorts[proxyURL.Scheme]; !ok {
			return nil, fmt.Errorf("unsupported proxy scheme %q, use http, https or socks5", proxyURL.Scheme)
		}
		if err == nil { // a failed selection is not dialed, no need to exempt its address
			p.proxyAddrs.LoadOrStore(ProxyDialAddr(proxyURL), struct{}{})
		}
	}
	return proxyURL, err
}

func (p *Policy) NewHTTPTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 p.Proxy,
		DialContext:           p.dialContext(true),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}
