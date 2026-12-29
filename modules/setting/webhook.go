// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"net/url"

	"gitea.dev/modules/log"
)

// Webhook settings
var Webhook = withDefaults(struct {
	QueueLength    int
	DeliverTimeout int
	SkipTLSVerify  bool
	Types          []string `ini:"-"`
	PagingNum      int
	ProxyURL       string
	ProxyURLFixed  *url.URL `ini:"-"`
	ProxyHosts     []string
}{
	ProxyHosts: []string{},
}, "webhook")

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
