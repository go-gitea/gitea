// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"net/url"

	"gitea.dev/modules/log"
)

// Proxy settings
var Proxy = struct {
	// Enable the proxy, all requests to external via HTTP will be affected
	Enabled bool `ini:"PROXY_ENABLED"`

	// Proxy server URL, support http://, https://, socks5://, blank will follow environment http_proxy/https_proxy/no_proxy
	ProxyURL      string
	ProxyURLFixed *url.URL `ini:"-"`

	// Comma separated list of host names requiring proxy. Glob patterns (*) are accepted; use ** to match all hosts.
	ProxyHosts []string
}{
	Enabled:    false,
	ProxyURL:   "",
	ProxyHosts: []string{},
}

var defaultProxy = Proxy

func loadProxyFrom(rootCfg ConfigProvider) {
	Proxy = defaultProxy
	mustMapSetting(rootCfg, "proxy", &Proxy)
	if Proxy.ProxyURL != "" {
		var err error
		Proxy.ProxyURLFixed, err = url.Parse(Proxy.ProxyURL)
		if err != nil {
			LogStartupProblem(1, log.ERROR, "Global PROXY_URL is not valid")
			Proxy.ProxyURL = ""
		}
	}
}
