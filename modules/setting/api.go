// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// API settings
var API = struct {
	// Enables the API documentation endpoints (/api/swagger, /api/v1/swagger, …). True or false.
	EnableSwagger bool
	SwaggerURL    string `ini:"-"`

	// Max number of items in a page
	MaxResponseItems int

	// Default paging number of api
	DefaultPagingNum int

	// Default and maximum number of items per page for git trees api
	DefaultGitTreesPerPage int

	// Default max size of a blob returned by the blobs API (default is 10MiB)
	DefaultMaxBlobSize int64

	// Default max combined size of all blobs returned by the files API (default is 100MiB)
	DefaultMaxResponseSize int64
}{
	EnableSwagger:          true,
	SwaggerURL:             "",
	MaxResponseItems:       50,
	DefaultPagingNum:       30,
	DefaultGitTreesPerPage: 1000,
	DefaultMaxBlobSize:     10485760,
	DefaultMaxResponseSize: 104857600,
}

var defaultAPI = API

func loadAPIFrom(rootCfg ConfigProvider) {
	API = defaultAPI
	mustMapSetting(rootCfg, "api", &API)
	API.SwaggerURL = AppURL + "api/swagger"
}
