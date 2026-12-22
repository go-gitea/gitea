// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package egress

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"

	"gitea.dev/modules/egress/policy"
	"gitea.dev/modules/proxy"
	"gitea.dev/modules/setting"

	"golang.org/x/net/http/httpproxy"
)

func NewMigrationPolicy() *policy.Policy {
	return newMigrationPolicy(proxy.Proxy())
}

// NewGitPolicy returns the migrations policy for the git proxy, keeping git's own proxy choice
func NewGitPolicy() (*policy.Policy, error) {
	selectProxy, err := gitProxySelector()
	if err != nil {
		return nil, err
	}
	// local targets are dialed directly: through an operator proxy they would name the proxy's own host
	return newMigrationPolicy(func(req *http.Request) (*url.URL, error) {
		if isLocalHost(req.URL.Hostname()) {
			return nil, nil //nolint:nilnil // a nil URL selects a direct connection, per the http.Transport.Proxy contract
		}
		return selectProxy(req)
	}), nil
}

// isLocalHost reports whether host names the local machine: loopback names and
// addresses, which an operator proxy would resolve as its own host
func isLocalHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && (ip.Unmap().IsLoopback() || ip.IsUnspecified())
}

// gitProxySelector picks proxies like git did: [git.config] http.proxy, else a [proxy] PROXY_URL, else the environment incl. ALL_PROXY
func gitProxySelector() (func(*http.Request) (*url.URL, error), error) {
	env := httpproxy.FromEnvironment()
	if rawURL, ok := setting.GitConfig.Options["http.proxy"]; ok {
		gitProxy, err := normalizeGitProxy(rawURL)
		if err != nil {
			return nil, fmt.Errorf("[git.config] http.proxy: %w", err)
		}
		env.HTTPProxy, env.HTTPSProxy = gitProxy, gitProxy
		return requestProxy(env), nil
	}
	if setting.Proxy.Enabled && setting.Proxy.ProxyURL != "" {
		return proxy.Proxy(), nil
	}
	allProxy := cmp.Or(os.Getenv("all_proxy"), os.Getenv("ALL_PROXY"))
	env.HTTPProxy, env.HTTPSProxy = cmp.Or(env.HTTPProxy, allProxy), cmp.Or(env.HTTPSProxy, allProxy)
	return requestProxy(env), nil
}

func requestProxy(cfg *httpproxy.Config) func(*http.Request) (*url.URL, error) {
	proxyFunc := cfg.ProxyFunc()
	return func(req *http.Request) (*url.URL, error) { return proxyFunc(req.URL) }
}

// normalizeGitProxy reads a proxy URL the way git reads http.proxy: http is the default scheme, 1080 curl's default port
func normalizeGitProxy(rawURL string) (string, error) {
	if rawURL == "" {
		return "", nil
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "http://" + rawURL
	}
	proxyURL, err := url.Parse(rawURL)
	if err != nil {
		return "", errors.New("invalid URL") // the parse error would echo its credentials
	}
	if proxyURL.Scheme == "http" && proxyURL.Port() == "" {
		proxyURL.Host = net.JoinHostPort(proxyURL.Hostname(), "1080")
	}
	return proxyURL.String(), nil
}

func newMigrationPolicy(selectProxy func(*http.Request) (*url.URL, error)) *policy.Policy {
	mig := setting.Egress.Migrations
	return policy.NewPolicy("migrations", mig.Mode,
		policy.WithAllowRules(mig.Allow, mig.AllowKey),
		policy.WithBlockRules(mig.Deny, mig.DenyKey),
		policy.WithProxy(selectProxy),
		policy.WithPreresolve(setting.EgressPreresolve))
}

func NewWebhookPolicy() *policy.Policy {
	hook := setting.Egress.Webhook
	return policy.NewPolicy("webhook", hook.Mode,
		policy.WithAllowRules(hook.Allow, hook.AllowKey),
		policy.WithBlockRules(hook.Deny, hook.DenyKey),
		policy.WithProxy(proxy.WebHookProxy()),
		policy.WithPreresolve(setting.EgressPreresolve))
}

func NewSecurityPolicy(usage string) *policy.Policy {
	def := setting.Egress.Default
	return policy.NewPolicy(usage, def.Mode,
		policy.WithAllowRules(def.Allow, def.AllowKey),
		policy.WithBlockRules(def.Deny, def.DenyKey),
		policy.WithProxy(proxy.Proxy()),
		policy.WithPreresolve(setting.EgressPreresolve))
}
