// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

type OtherConfig struct {
	// Show version information about Gitea and Go in the footer
	ShowFooterVersion bool

	// Show template execution time in the footer
	ShowFooterTemplateLoadTime bool

	// Show the "powered by" text in the footer
	ShowFooterPoweredBy bool

	// Generate sitemap. Defaults to `true`.
	EnableSitemap bool

	// Enable/Disable RSS/Atom feed
	EnableFeed bool
}

var Other = OtherConfig{
	ShowFooterVersion:          true,
	ShowFooterTemplateLoadTime: true,
	ShowFooterPoweredBy:        true,
	EnableSitemap:              true,
	EnableFeed:                 true,
}

var defaultOther = Other

func loadOtherFrom(rootCfg ConfigProvider) {
	Other = defaultOther
	mustMapSetting(rootCfg, "other", &Other)
}
