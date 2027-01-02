// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"net/url"
)

// Proxy settings
var Proxy = withDefaults(struct {
	Enabled       bool `ini:"PROXY_ENABLED"`
	ProxyURL      string
	ProxyURLFixed *url.URL `ini:"-"`
	ProxyHosts    []string
}{
	ProxyHosts: []string{},
}, "proxy")

var defaultProxy = Proxy

func loadProxyFrom(rootCfg ConfigProvider) {
	Proxy = defaultProxy
	mustMapSetting(rootCfg, "proxy", &Proxy)
	if Proxy.ProxyURL != "" {
		Proxy.ProxyURLFixed, _ = url.Parse(Proxy.ProxyURL)
	}
}
