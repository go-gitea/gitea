// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"time"
)

// CORSConfig defines CORS settings
var CORSConfig = struct {
	// More information about CORS can be found here: https://developer.mozilla.org/en-US/docs/Web/HTTP/CORS#The_HTTP_response_headers
	// enable cors headers (disabled by default)
	Enabled bool

	// list of requesting origins that are allowed, eg: "https://*.example.com"
	AllowDomain []string // FIXME: this option is from legacy code, it actually works as "AllowedOrigins". When refactoring in the future, the config option should also be renamed together.

	// list of methods allowed to request
	Methods []string

	// max time to cache response
	MaxAge time.Duration

	// allow request with credentials
	AllowCredentials bool

	// headers to permit
	Headers []string
}{
	AllowDomain: []string{"*"},
	Methods:     []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
	Headers:     []string{"Content-Type", "User-Agent"},
	MaxAge:      10 * time.Minute,
}

var defaultCORSConfig = CORSConfig

func loadCorsFrom(rootCfg ConfigProvider) {
	CORSConfig = defaultCORSConfig
	mustMapSetting(rootCfg, "cors", &CORSConfig)
}
