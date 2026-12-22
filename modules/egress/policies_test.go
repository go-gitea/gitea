// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package egress

import (
	"net"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"gitea.dev/modules/egress/policy"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	require.NoError(t, err)
	return u
}

func mustRule(t *testing.T, spec policy.RuleSpec) policy.Rule {
	t.Helper()
	rule, err := policy.NewRule(spec)
	require.NoError(t, err)
	return rule
}

func TestNewMigrationPolicy(t *testing.T) {
	defer test.MockVariableValue(&setting.Egress)()
	for _, tc := range []struct {
		allow, block []policy.Rule
		mode         policy.Mode
		target       string
		want         bool
	}{
		{target: "https://1.2.3.4", want: true},
		{allow: []policy.Rule{mustRule(t, policy.RuleSpec{Domains: []string{"github.com"}})}, target: "https://10.0.0.1"},            // a hostname allow doesn't cover a private IP
		{allow: []policy.Rule{mustRule(t, policy.RuleSpec{Domains: []string{"github.com"}})}, target: "https://8.8.8.8", want: true}, // lax exempts public targets
		{allow: []policy.Rule{mustRule(t, policy.RuleSpec{Domains: []string{"github.com"}})}, mode: policy.Strict, target: "https://8.8.8.8"},
		{block: []policy.Rule{mustRule(t, policy.RuleSpec{CIDRs: []string{"8.8.0.0/16"}})}, target: "https://8.8.8.8"},
	} {
		setting.Egress.Migrations = setting.EgressPolicy{Mode: tc.mode, Allow: tc.allow, Deny: tc.block}
		u, err := url.Parse(tc.target)
		require.NoError(t, err)
		err = NewMigrationPolicy().CheckHostIPs(t.Context(), u)
		assert.Equal(t, tc.want, err == nil, "%+v: %v", tc, err)
	}
}

func TestWebhookPolicyProxy(t *testing.T) {
	proxyURL := &url.URL{Scheme: "http", Host: "localhost:8080"}
	defer test.MockVariableValue(&setting.Egress)()
	defer test.MockVariableValue(&setting.Webhook.ProxyURL, proxyURL.String())()
	defer test.MockVariableValue(&setting.Webhook.ProxyURLFixed, proxyURL)()
	defer test.MockVariableValue(&setting.Webhook.ProxyHosts, []string{"*.discordapp.com", "discordapp.com"})()
	setting.Egress.Webhook = setting.EgressPolicy{Mode: policy.Lax, Allow: []policy.Rule{
		mustRule(t, policy.RuleSpec{Domains: []string{"discordapp.com", "s.discordapp.com"}}),
	}}
	selectProxy := NewWebhookPolicy().Proxy

	for target, want := range map[string]string{
		"https://discordapp.com/api/webhooks/xxxxxxxxx/xxxxxxxxxxxxxxxxxxx": proxyURL.String(),
		"http://s.discordapp.com/assets/xxxxxx":                             proxyURL.String(),
		"http://github.com/a/b":                                             "",
		"http://www.discordapp.com/assets/xxxxxx":                           proxyURL.String(),
	} {
		req, err := http.NewRequest(http.MethodPost, target, nil)
		require.NoError(t, err)
		req.Host = ""
		u, err := selectProxy(req)
		require.NoError(t, err, target)
		if want == "" {
			assert.Nil(t, u, target)
		} else {
			assert.Equal(t, want, u.String(), target)
		}
	}
	// proxied targets are prechecked by the transport wrapper (policy.TestTransportRoundTrip),
	// not by the selector, so WrapTransport returns the wrapper, not a bare *http.Transport
	assert.IsNotType(t, &http.Transport{}, NewWebhookPolicy().WrapTransport(policy.DefaultHTTPTransport()))
}

func TestWebhookPolicyNeedsIPAllow(t *testing.T) {
	defer test.MockVariableValue(&setting.Egress)()
	setting.Egress.Webhook = setting.EgressPolicy{Mode: policy.Lax, Allow: []policy.Rule{
		mustRule(t, policy.RuleSpec{Domains: []string{"localhost"}}),
	}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	dial := func() error {
		tcpAddr, ok := ln.Addr().(*net.TCPAddr)
		require.True(t, ok)
		target := net.JoinHostPort("localhost", strconv.Itoa(tcpAddr.Port))
		conn, err := NewWebhookPolicy().NewDialContext()(t.Context(), "tcp", target)
		if err == nil {
			_ = conn.Close()
		}
		return err
	}
	assert.ErrorIs(t, dial(), policy.ErrDenied) // a host name entry doesn't cover the loopback address
	setting.Egress.Webhook.Allow = []policy.Rule{mustRule(t, policy.RuleSpec{CIDRs: []string{"loopback"}})}
	assert.NoError(t, dial()) // an IP entry does
	setting.Egress.Webhook.Deny = setting.Egress.Webhook.Allow
	assert.ErrorIs(t, dial(), policy.ErrDenied) // deny rules win
}

func TestSecurityPolicy(t *testing.T) {
	defer test.MockVariableValue(&setting.Egress)()
	setting.Egress.Default = setting.EgressPolicy{Mode: policy.Lax, Allow: []policy.Rule{
		mustRule(t, policy.RuleSpec{Domains: []string{"avatars.example.com"}}),
	}}
	lax := NewSecurityPolicy("test")
	assert.NoError(t, lax.CheckHost(mustURL(t, "https://avatars.example.com")))
	assert.NoError(t, lax.CheckHost(mustURL(t, "https://8.8.8.8"))) // lax exempts public targets
	assert.Error(t, lax.CheckHost(mustURL(t, "https://10.0.0.1")))  // restricted targets still need an allow entry

	setting.Egress.Default.Mode = policy.Strict
	strict := NewSecurityPolicy("test")
	assert.NoError(t, strict.CheckHost(mustURL(t, "https://avatars.example.com")))
	assert.Error(t, strict.CheckHost(mustURL(t, "https://8.8.8.8")))

	setting.Egress.Default.Deny = setting.Egress.Default.Allow
	assert.Error(t, NewSecurityPolicy("test").CheckHost(mustURL(t, "https://avatars.example.com"))) // deny rules win
}

func TestPolicyDenialsNameSourceKeys(t *testing.T) {
	defer test.MockVariableValue(&setting.Egress)()

	t.Run("migrations", func(t *testing.T) {
		setting.Egress.Migrations = setting.EgressPolicy{
			Mode:     policy.Strict,
			Deny:     []policy.Rule{mustRule(t, policy.RuleSpec{Name: "migrations.BLOCKED_HOST_LIST", Domains: []string{"evil.com"}})},
			DenyKey:  "migrations.BLOCKED_HOST_LIST",
			AllowKey: "migrations.ALLOWED_HOST_LIST",
		}
		p := NewMigrationPolicy()
		err := p.CheckHost(mustURL(t, "https://evil.com"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "(check your migrations.BLOCKED_HOST_LIST setting)")
		assert.Contains(t, err.Error(), `matched by rule "migrations.BLOCKED_HOST_LIST"`)

		err = p.CheckHost(mustURL(t, "https://other.com"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "(check your migrations.ALLOWED_HOST_LIST setting)")
	})

	t.Run("webhook", func(t *testing.T) {
		setting.Egress.Webhook = setting.EgressPolicy{Mode: policy.Strict, AllowKey: "webhook.ALLOWED_HOST_LIST"}
		err := NewWebhookPolicy().CheckHost(mustURL(t, "https://other.com"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "(check your webhook.ALLOWED_HOST_LIST setting)")
	})

	t.Run("security", func(t *testing.T) {
		setting.Egress.Default = setting.EgressPolicy{Mode: policy.Strict, AllowKey: "security.ALLOWED_HOST_LIST"}
		err := NewSecurityPolicy("test").CheckHost(mustURL(t, "https://other.com"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "(check your security.ALLOWED_HOST_LIST setting)")
	})
}

func TestConstructorsWirePreresolve(t *testing.T) {
	defer test.MockVariableValue(&setting.Egress)()
	defer test.MockVariableValue(&setting.EgressPreresolve, true)()

	allowLocal := setting.EgressPolicy{Mode: policy.Lax, Allow: []policy.Rule{
		mustRule(t, policy.RuleSpec{Domains: []string{"localhost"}}),
	}}
	for name, ctor := range map[string]func() *policy.Policy{
		"migrations": func() *policy.Policy { setting.Egress.Migrations = allowLocal; return NewMigrationPolicy() },
		"webhook":    func() *policy.Policy { setting.Egress.Webhook = allowLocal; return NewWebhookPolicy() },
		"security":   func() *policy.Policy { setting.Egress.Default = allowLocal; return NewSecurityPolicy("test") },
	} {
		t.Run(name, func(t *testing.T) {
			u := mustURL(t, "https://localhost")
			setting.EgressPreresolve = true
			assert.Error(t, ctor().CheckHostIPs(t.Context(), u), "preresolution resolves localhost to a restricted address a name-only allow does not cover")
			setting.EgressPreresolve = false
			assert.NoError(t, ctor().CheckHostIPs(t.Context(), u), "without preresolution the name-only screen allows the matched name")
		})
	}
}

func TestConstructorsFillPortDefaultsWithOwnMode(t *testing.T) {
	defer test.MockVariableValue(&setting.Egress)()
	portless := mustRule(t, policy.RuleSpec{CIDRs: []string{"10.0.0.0/8"}})
	// as the loader produces them: a strict default and a lax scope inheriting its rule
	setting.Egress.Default = setting.EgressPolicy{Mode: policy.Strict, Allow: []policy.Rule{portless}}
	setting.Egress.Webhook = setting.EgressPolicy{Mode: policy.Lax, Allow: []policy.Rule{portless}}

	assert.NoError(t, NewSecurityPolicy("test").CheckHost(mustURL(t, "http://10.0.0.5:80")))
	assert.Error(t, NewSecurityPolicy("test").CheckHost(mustURL(t, "http://10.0.0.5:8080")), "the default policy fills the strict web ports")
	assert.NoError(t, NewWebhookPolicy().CheckHost(mustURL(t, "http://10.0.0.5:8080")), "the scope fills with its own lax mode, not the global strict one")
}

func TestNewGitPolicy(t *testing.T) {
	gitConfig := map[string]string{"http.proxy": "proxy.corp"}
	defer test.MockVariableValue(&setting.GitConfig.Options, gitConfig)()
	gitPolicy, err := NewGitPolicy()
	require.NoError(t, err)
	selected, err := gitPolicy.Proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: "git.example.com"}})
	require.NoError(t, err)
	assert.Equal(t, "http://proxy.corp:1080", selected.String())

	// local targets are dialed directly: through the operator proxy they would name the proxy's own host
	for _, host := range []string{"localhost", "git.localhost.", "127.0.0.2", "::1", "::ffff:127.0.0.1", "0.0.0.0", "::"} {
		selected, err := gitPolicy.Proxy(&http.Request{URL: &url.URL{Scheme: "https", Host: net.JoinHostPort(host, "443")}})
		require.NoError(t, err, host)
		assert.Nil(t, selected, host)
	}

	gitConfig["http.proxy"] = "http://user:secret@[::1"
	_, err = NewGitPolicy()
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret")
}
