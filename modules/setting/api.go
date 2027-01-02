// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// API settings
var API = withDefaults(struct {
	EnableSwagger          bool
	SwaggerURL             string `ini:"-"`
	MaxResponseItems       int
	DefaultPagingNum       int
	DefaultGitTreesPerPage int
	DefaultMaxBlobSize     int64
	DefaultMaxResponseSize int64
}{}, "api")

var defaultAPI = API

func loadAPIFrom(rootCfg ConfigProvider) {
	API = defaultAPI
	mustMapSetting(rootCfg, "api", &API)
	API.SwaggerURL = AppURL + "api/swagger"
}
