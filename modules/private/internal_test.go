// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package private

import (
	"net"
	"testing"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInternalAPITLSConfig(t *testing.T) {
	cases := []struct {
		name     string
		protocol setting.Scheme
		localURL string
		local    bool
	}{
		// HTTPUnix always dials the unix socket (a local target), whatever LOCAL_ROOT_URL says
		{"unix socket", setting.HTTPUnix, "https://gitea.example.com/", true},
		{"localhost", setting.HTTP, "http://localhost:3000/", true},
		{"loopback ipv4", setting.HTTPS, "https://127.0.0.1:3000/", true},
		{"loopback ipv6", setting.HTTPS, "https://[::1]:3000/", true},
		{"unspecified ipv4", setting.HTTPS, "https://0.0.0.0:3000/", true},
		{"unspecified ipv6", setting.HTTPS, "https://[::]:3000/", true},
		// any other LOCAL_ROOT_URL is a real network hop and must be verified
		{"remote host", setting.HTTPS, "https://gitea.internal:443/", false},
		{"remote ip", setting.HTTPS, "https://192.0.2.5:3000/", false},
		// an unparseable LOCAL_ROOT_URL is a hard misconfiguration; fail closed to verification
		{"invalid url", setting.HTTPS, "://bad", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			config := internalAPITLSConfig(c.protocol, c.localURL, "gitea.example.com")
			assert.Equal(t, c.local, config.InsecureSkipVerify)
			assert.Equal(t, util.Iif(c.local, "gitea.example.com", ""), config.ServerName)
		})
	}

	defer test.MockVariableValue(&setting.HTTPPort, "3000")()

	t.Run("own addresses", func(t *testing.T) {
		addrs, err := net.InterfaceAddrs()
		require.NoError(t, err)
		for _, addr := range addrs {
			ip, _, err := net.ParseCIDR(addr.String())
			require.NoError(t, err)
			isLocal := func(httpAddr, port string) bool {
				defer test.MockVariableValue(&setting.HTTPAddr, httpAddr)()
				localURL := "https://" + net.JoinHostPort(ip.String(), port) + "/"
				return internalAPITLSConfig(setting.HTTPS, localURL, "gitea.example.com").InsecureSkipVerify
			}
			assert.True(t, isLocal(ip.String(), "3000"), ip)
			assert.Equal(t, ip.IsLoopback(), isLocal(ip.String(), "443"), ip)
			assert.Equal(t, ip.IsLoopback(), isLocal("0.0.0.0", "3000"), ip)
		}
	})

	t.Run("listen address of another host", func(t *testing.T) {
		defer test.MockVariableValue(&setting.HTTPAddr, "192.0.2.5")()
		assert.False(t, internalAPITLSConfig(setting.HTTPS, "https://192.0.2.5:3000/", "gitea.example.com").InsecureSkipVerify)
	})
}
