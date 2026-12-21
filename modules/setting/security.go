// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"net/url"
	"os"
	"strings"

	"gitea.dev/modules/auth/password/hash"
	"gitea.dev/modules/egress/policy"
	"gitea.dev/modules/generate"
	"gitea.dev/modules/log"
)

// Security settings
var Security = struct {
	// TODO: move more settings to this struct in future
	XFrameOptions       string
	XContentTypeOptions string

	ContentSecurityPolicyGeneral string // it only supports empty (default policy) or "unset", maybe it can support more in the future
	EgressMode                   string
	AllowedHostList              string
}{
	XFrameOptions:       "SAMEORIGIN",
	XContentTypeOptions: "nosniff",
	EgressMode:          "lax",
}

// normalizePolicyMode validates a lax/strict egress policy EGRESS_MODE value, empty defaults to lax
func normalizePolicyMode(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case "":
		return "lax"
	case "lax", "strict":
		return mode
	default:
		log.Fatal("Invalid egress policy EGRESS_MODE %q, use lax or strict", mode)
		return ""
	}
}

// checkHostList reports the entries an egress host list drops, a dropped block entry would allow a blocked host so it stops startup
func checkHostList(key, hostList string, isBlockList bool) {
	rejected := policy.NewAllowList(hostList, policy.Lax).Rejected()
	for _, reason := range rejected {
		LogStartupProblem(1, log.ERROR, "%s ignores an invalid entry: %s", key, reason)
	}
	if isBlockList && len(rejected) > 0 {
		log.Fatal("%s has invalid entries, fix them so no blocked host is allowed", key)
	}
}

var (
	InstallLock                        bool
	SecretKey                          string
	InternalToken                      string // internal access token
	LogInRememberDays                  int
	CookieRememberName                 string
	ReverseProxyAuthUser               string
	ReverseProxyAuthEmail              string
	ReverseProxyAuthFullName           string
	ReverseProxyLimit                  int
	ReverseProxyLogoutRedirect         string
	ReverseProxyTrustedProxies         []string
	MinPasswordLength                  int
	DisableGitHooks                    = true
	DisableWebhooks                    bool
	OnlyAllowPushIfGiteaEnvironmentSet bool
	PasswordComplexity                 []string
	PasswordHashAlgo                   string
	PasswordCheckPwn                   bool
	DisableQueryAuthToken              bool
	RecordUserSignupMetadata           = false
	TwoFactorAuthEnforced              = false
)

// loadSecret load the secret from ini by uriKey or verbatimKey, only one of them could be set
// If the secret is loaded from uriKey (file), the file should be non-empty, to guarantee the behavior stable and clear.
func loadSecret(sec ConfigSection, uriKey, verbatimKey string) string {
	// don't allow setting both URI and verbatim string
	uri := sec.Key(uriKey).String()
	verbatim := sec.Key(verbatimKey).String()
	if uri != "" && verbatim != "" {
		log.Fatal("Cannot specify both %s and %s", uriKey, verbatimKey)
	}

	// if we have no URI, use verbatim
	if uri == "" {
		return verbatim
	}

	tempURI, err := url.Parse(uri)
	if err != nil {
		log.Fatal("Failed to parse %s (%s): %v", uriKey, uri, err)
	}
	switch tempURI.Scheme {
	case "file":
		buf, err := os.ReadFile(tempURI.RequestURI())
		if err != nil {
			log.Fatal("Failed to read %s (%s): %v", uriKey, tempURI.RequestURI(), err)
		}
		val := strings.TrimSpace(string(buf))
		if val == "" {
			// The file shouldn't be empty, otherwise we can not know whether the user has ever set the KEY or KEY_URI
			// For example: if INTERNAL_TOKEN_URI=file:///empty-file,
			// Then if the token is re-generated during installation and saved to INTERNAL_TOKEN
			// Then INTERNAL_TOKEN and INTERNAL_TOKEN_URI both exist, that's a fatal error (they shouldn't)
			log.Fatal("Failed to read %s (%s): the file is empty", uriKey, tempURI.RequestURI())
		}
		return val

	// only file URIs are allowed
	default:
		log.Fatal("Unsupported URI-Scheme %q (%q = %q)", tempURI.Scheme, uriKey, uri)
		return ""
	}
}

// generateSaveInternalToken generates and saves the internal token to app.ini
func generateSaveInternalToken(rootCfg ConfigProvider) {
	token, err := generate.NewInternalToken()
	if err != nil {
		log.Fatal("Error generate internal token: %v", err)
	}

	InternalToken = token
	saveCfg, err := rootCfg.PrepareSaving()
	if err != nil {
		log.Fatal("Error saving internal token: %v", err)
	}
	rootCfg.Section("security").Key("INTERNAL_TOKEN").SetValue(token)
	saveCfg.Section("security").Key("INTERNAL_TOKEN").SetValue(token)
	if err = saveCfg.Save(); err != nil {
		log.Fatal("Error saving internal token: %v", err)
	}
}

type securityOptions struct {
	LoginRememberDays          int
	CookieRememberName         string
	ReverseProxyAuthUser       string `ini:"REVERSE_PROXY_AUTHENTICATION_USER"`
	ReverseProxyAuthEmail      string `ini:"REVERSE_PROXY_AUTHENTICATION_EMAIL"`
	ReverseProxyAuthFullName   string `ini:"REVERSE_PROXY_AUTHENTICATION_FULL_NAME"`
	ReverseProxyLimit          int
	ReverseProxyLogoutRedirect string
	ReverseProxyTrustedProxies []string

	MinPasswordLength  int
	PasswordHashAlgo   string
	PasswordCheckPwn   bool
	PasswordComplexity []string
	TwoFactorAuth      string

	DisableGitHooks                    bool
	DisableWebhooks                    bool
	OnlyAllowPushIfGiteaEnvironmentSet bool
	DisableQueryAuthToken              bool
	RecordUserSignupMetadata           bool
}

func loadSecurityOptions(rootCfg ConfigProvider) securityOptions {
	opts := securityOptions{
		LoginRememberDays:                  31,
		CookieRememberName:                 "gitea_remember",
		ReverseProxyAuthUser:               "X-WEBAUTH-USER",
		ReverseProxyAuthEmail:              "X-WEBAUTH-EMAIL",
		ReverseProxyAuthFullName:           "X-WEBAUTH-FULLNAME",
		ReverseProxyLimit:                  1,
		ReverseProxyTrustedProxies:         []string{"127.0.0.0/8", "::1/128"},
		MinPasswordLength:                  8,
		PasswordComplexity:                 []string{"off"},
		DisableGitHooks:                    true,
		OnlyAllowPushIfGiteaEnvironmentSet: true,
		DisableQueryAuthToken:              true,
	}
	mustMapSetting(rootCfg, "security", &opts)
	return opts
}

var defaultSecurity = Security

func loadSecurityFrom(rootCfg ConfigProvider) {
	Security = defaultSecurity
	sec := rootCfg.Section("security")
	opts := loadSecurityOptions(rootCfg)
	LogInRememberDays = opts.LoginRememberDays
	SecretKey = loadSecret(sec, "SECRET_KEY_URI", "SECRET_KEY")
	if SecretKey == "" {
		// FIXME: https://github.com/go-gitea/gitea/issues/16832
		// Until it supports rotating an existing secret key, we shouldn't move users off of the widely used default value
		SecretKey = "!#@FDEWREWR&*("
	}

	CookieRememberName = opts.CookieRememberName
	ReverseProxyAuthUser = opts.ReverseProxyAuthUser
	ReverseProxyAuthEmail = opts.ReverseProxyAuthEmail
	ReverseProxyAuthFullName = opts.ReverseProxyAuthFullName
	ReverseProxyLimit = opts.ReverseProxyLimit
	ReverseProxyLogoutRedirect = opts.ReverseProxyLogoutRedirect
	ReverseProxyTrustedProxies = opts.ReverseProxyTrustedProxies

	MinPasswordLength = opts.MinPasswordLength
	PasswordCheckPwn = opts.PasswordCheckPwn
	DisableGitHooks = opts.DisableGitHooks
	DisableWebhooks = opts.DisableWebhooks
	OnlyAllowPushIfGiteaEnvironmentSet = opts.OnlyAllowPushIfGiteaEnvironmentSet
	RecordUserSignupMetadata = opts.RecordUserSignupMetadata

	// Ensure that the provided default hash algorithm is a valid hash algorithm
	var algorithm *hash.PasswordHashAlgorithm
	PasswordHashAlgo, algorithm = hash.SetDefaultPasswordHashAlgorithm(opts.PasswordHashAlgo)
	if algorithm == nil {
		log.Fatal("The provided password hash algorithm was invalid: %s", opts.PasswordHashAlgo)
	}

	mustMapSetting(rootCfg, "security", &Security)
	egressModeSet := sec.HasKey("EGRESS_MODE")
	Security.EgressMode = normalizePolicyMode(Security.EgressMode)
	checkHostList("[security] ALLOWED_HOST_LIST", Security.AllowedHostList, false)
	if Security.AllowedHostList != "" && !egressModeSet {
		LogStartupProblem(1, log.WARN, "[security] ALLOWED_HOST_LIST only restricts private hosts in the default lax mode, set EGRESS_MODE = strict to allow only the listed hosts, or lax to keep this")
	}

	switch opts.TwoFactorAuth {
	case "":
	case "enforced":
		TwoFactorAuthEnforced = true
	default:
		log.Fatal("Invalid two-factor auth option: %s", opts.TwoFactorAuth)
	}

	InternalToken = loadSecret(sec, "INTERNAL_TOKEN_URI", "INTERNAL_TOKEN")
	if InstallLock && InternalToken == "" {
		// if Gitea has been installed but the InternalToken hasn't been generated (upgrade from an old release), we should generate
		// some users do cluster deployment, they still depend on this auto-generating behavior.
		generateSaveInternalToken(rootCfg)
	}

	PasswordComplexity = make([]string, 0, len(opts.PasswordComplexity))
	for _, name := range opts.PasswordComplexity {
		name := strings.ToLower(strings.Trim(name, `"`))
		if name != "" {
			PasswordComplexity = append(PasswordComplexity, name)
		}
	}

	DisableQueryAuthToken = opts.DisableQueryAuthToken
	if !DisableQueryAuthToken {
		LogStartupProblem(1, log.WARN, "Deprecation: config option `[security].DISABLE_QUERY_AUTH_TOKEN = false` enables URL query tokens, clients should send tokens in the Authorization header instead")
	}
}
