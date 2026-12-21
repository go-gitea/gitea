// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// Metrics settings
var Metrics = struct {
	Enabled                  bool
	Token                    string
	EnabledIssueByLabel      bool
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
