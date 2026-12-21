// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"cmp"
	"net/http"
	"path/filepath"
	"strings"

	"gitea.dev/modules/util"
)

// SessionConfig defines Session settings
var SessionConfig = struct {
	Provider string
	// Provider configuration, it's corresponding to provider.
	ProviderConfig string
	// Cookie name to save session ID. Default is "MacaronSession".
	CookieName string
	// Cookie path to store. Default is "/".
	CookiePath string `ini:"-"`
	// GC interval time in seconds. Default is 3600.
	Gclifetime int64 `ini:"GC_INTERVAL_TIME"`
	// Max life time in seconds. Default is whatever GC interval time is.
	Maxlifetime int64 `ini:"SESSION_LIFE_TIME"`
	// Use HTTPS only. Default is false.
	Secure bool `ini:"COOKIE_SECURE"`
	// Cookie domain name. Default is empty.
	Domain string
	// SameSite declares if your cookie should be restricted to a first-party or same-site context. Valid strings are "none", "lax", "strict". Default is "lax"
	SameSite http.SameSite `ini:"-"`
}{
	Provider:    "memory", // the "Install" page doesn't load the [session] config
	CookieName:  "gitea_session",
	Gclifetime:  86400,
	Maxlifetime: 86400,
	SameSite:    http.SameSiteLaxMode,
}

var defaultSessionConfig = SessionConfig

func loadSessionFrom(rootCfg ConfigProvider) {
	SessionConfig = defaultSessionConfig
	SessionConfig.Provider = "file"
	SessionConfig.Secure = strings.HasPrefix(strings.ToLower(AppURL), "https://")
	mustMapSetting(rootCfg, "session", &SessionConfig)

	switch SessionConfig.Provider {
	case "redis":
		SessionConfig.ProviderConfig = util.IfZero(SessionConfig.ProviderConfig, Redis.ConnStr)
	case "file":
		SessionConfig.ProviderConfig = util.IfZero(SessionConfig.ProviderConfig, filepath.Join(AppDataPath, "sessions"))
		if !filepath.IsAbs(SessionConfig.ProviderConfig) {
			// Although the "data path" should be used as Gitea's "data" base directory (work path sometimes is not writable),
			// document says the relative session path is based on the "work path", so keep the behavior
			SessionConfig.ProviderConfig = filepath.Join(AppWorkPath, SessionConfig.ProviderConfig)
		}
		checkOverlappedPath("[session].PROVIDER_CONFIG", SessionConfig.ProviderConfig)
	}

	// HINT: INSTALL-PAGE-COOKIE-INIT: the cookie system is not properly initialized on the "Install" page, so there is no CookiePath
	SessionConfig.CookiePath = util.IfZero(AppSubURL, "/")
	SessionConfig.Gclifetime = cmp.Or(max(SessionConfig.Gclifetime, 0), 3600)
	SessionConfig.Maxlifetime = cmp.Or(max(SessionConfig.Maxlifetime, 0), SessionConfig.Gclifetime)

	cookie := struct {
		SameSite string `enum:"none,lax,strict"`
	}{"lax"}
	mustMapSetting(rootCfg, "session", &cookie)
	switch cookie.SameSite {
	case "none":
		SessionConfig.SameSite = http.SameSiteNoneMode
	case "strict":
		SessionConfig.SameSite = http.SameSiteStrictMode
	default:
		SessionConfig.SameSite = http.SameSiteLaxMode
	}
}
