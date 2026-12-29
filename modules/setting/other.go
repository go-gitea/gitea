// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

type OtherConfig struct {
	ShowFooterVersion          bool
	ShowFooterTemplateLoadTime bool
	ShowFooterPoweredBy        bool
	EnableSitemap              bool
	EnableFeed                 bool
}

var Other = withDefaults(OtherConfig{}, "other")

var defaultOther = Other

func loadOtherFrom(rootCfg ConfigProvider) {
	Other = defaultOther
	mustMapSetting(rootCfg, "other", &Other)
}
