// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"net/url"

	"gitea.dev/modules/log"
)

// Proxy settings
var Proxy = struct {
	Enabled       bool     `ini:"PROXY_ENABLED"`
	ProxyURL      string   `ini:"PROXY_URL"`
	ProxyURLFixed *url.URL `ini:"-"`
	ProxyHosts    []string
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
