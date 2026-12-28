// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// Metrics settings
var Metrics = struct {
	// Enables metrics endpoint. True or false; default is false.
	Enabled bool

	// If you want to add authorization, specify a token here
	Token string

	// Enable issue by label metrics; default is false
	EnabledIssueByLabel bool

	// Enable issue by repository metrics; default is false
	EnabledIssueByRepository bool
}{
	Enabled:                  false,
	Token:                    "",
	EnabledIssueByLabel:      false,
	EnabledIssueByRepository: false,
}

var defaultMetrics = Metrics

func loadMetricsFrom(rootCfg ConfigProvider) {
	Metrics = defaultMetrics
	mustMapSetting(rootCfg, "metrics", &Metrics)
}
