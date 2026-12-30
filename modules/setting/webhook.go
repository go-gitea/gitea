// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"net/url"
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
		Webhook.ProxyURLFixed, _ = url.Parse(Webhook.ProxyURL)
	}
}
