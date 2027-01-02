// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"time"
)

// CORSConfig defines CORS settings
var CORSConfig = withDefaults(struct {
	Enabled          bool
	AllowDomain      []string // FIXME: this option is from legacy code, it actually works as "AllowedOrigins". When refactoring in the future, the config option should also be renamed together.
	Methods          []string
	MaxAge           time.Duration
	AllowCredentials bool
	Headers          []string
}{}, "cors")

var defaultCORSConfig = CORSConfig

func loadCorsFrom(rootCfg ConfigProvider) {
	CORSConfig = defaultCORSConfig
	mustMapSetting(rootCfg, "cors", &CORSConfig)
}
