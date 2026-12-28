// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"net/url"

	"gitea.dev/modules/log"
)

// Webhook settings
var Webhook = struct {
	// Hook task queue length, increase if webhook shooting starts hanging
	QueueLength int

	// Deliver timeout in seconds
	DeliverTimeout int

	// Allow insecure certification
	SkipTLSVerify bool
	Types         []string `ini:"-"`

	// Number of history information in each page
	PagingNum int

	// Proxy server URL, support http://, https://, socks5://, blank will follow environment http_proxy/https_proxy
	ProxyURL      string
	ProxyURLFixed *url.URL `ini:"-"`

	// Comma separated list of host names requiring proxy. Glob patterns (*) are accepted; use ** to match all hosts.
	ProxyHosts []string
}{
	QueueLength:    1000,
	DeliverTimeout: 5,
	SkipTLSVerify:  false,
	PagingNum:      10,
	ProxyURL:       "",
	ProxyHosts:     []string{},
}

var defaultWebhook = Webhook

func loadWebhookFrom(rootCfg ConfigProvider) {
	Webhook = defaultWebhook
	mustMapSetting(rootCfg, "webhook", &Webhook)
	Webhook.Types = []string{"gitea", "gogs", "slack", "discord", "dingtalk", "telegram", "msteams", "feishu", "matrix", "wechatwork", "packagist"}
	if Webhook.ProxyURL != "" {
		var err error
		Webhook.ProxyURLFixed, err = url.Parse(Webhook.ProxyURL)
		if err != nil {
			LogStartupProblem(1, log.ERROR, "Webhook PROXY_URL is not valid")
			Webhook.ProxyURL = ""
		}
	}
}
