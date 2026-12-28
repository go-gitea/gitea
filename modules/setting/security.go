// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"net/url"
	"os"
	"slices"
	"strings"

	"gitea.dev/modules/auth/password/hash"
	"gitea.dev/modules/log"
)

// Security settings
var Security = struct {
	// The value of the X-Frame-Options HTTP header for all responses. Use "unset" to remove the header.
	XFrameOptions string

	// The value of the X-Content-Type-Options HTTP header for all responses. Use "unset" to remove the header.
	XContentTypeOptions string

	// The value of the general Content-Security-Policy for most web pages.
	// Leave it empty to apply the default policy, or set it to "unset" to disable Content-Security-Policy.
	ContentSecurityPolicyGeneral string // it only supports empty (default policy) or "unset", maybe it can support more in the future
}{
	XFrameOptions:       "SAMEORIGIN",
	XContentTypeOptions: "nosniff",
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

var (
	InstallLock                bool
	SecretKey                  string
	InternalToken              string // internal access token
	LogInRememberDays          int
	LogInRememberMe            string
	CookieRememberName         string
	ReverseProxyAuthUser       string
	ReverseProxyAuthEmail      string
	ReverseProxyAuthFullName   string
	ReverseProxyLimit          int
	ReverseProxyLogoutRedirect string
	ReverseProxyTrustedProxies []string
	MinPasswordLength          int
	DisableGitHooks            = true
	DisableWebhooks            bool
	PasswordComplexity         []string
	PasswordHashAlgo           string
	PasswordCheckPwn           bool
	DisableQueryAuthToken      bool
	RecordUserSignupMetadata   = false
	TwoFactorAuthEnforced      = false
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

type securityOptions struct {
	// How long to remember that a user is logged in before requiring relogin (in days)
	LoginRememberDays int

	// "Remember me" checkbox: checked, unchecked, always (hidden, always remember) or never (hidden, never remember).
	LoginRememberMe string

	// Name of cookie used to store authentication information.
	CookieRememberName string

	// URL or path that Gitea should redirect users to *after* performing its own logout.
	// Use this, if needed, when authentication is handled by a reverse proxy or SSO.
	// For example: "/my-sso/logout?return=/my-sso/home"
	ReverseProxyLogoutRedirect string

	// Reverse proxy authentication header name of user name, email, and full name
	ReverseProxyAuthUser     string `ini:"REVERSE_PROXY_AUTHENTICATION_USER"`
	ReverseProxyAuthEmail    string `ini:"REVERSE_PROXY_AUTHENTICATION_EMAIL"`
	ReverseProxyAuthFullName string `ini:"REVERSE_PROXY_AUTHENTICATION_FULL_NAME"`

	// Interpret the X-Real-IP, X-Forwarded-For or Forwarded header, in that order, and set this as the remote IP for the request.
	// The client port is taken from the header value or, with X-Real-IP, from X-Real-Port.
	ReverseProxyLimit int

	// List of IP addresses and networks separated by comma of trusted proxy servers. Use `*` to trust all.
	ReverseProxyTrustedProxies []string

	// The minimum password length for new Users
	MinPasswordLength int

	// Set to false to allow users with git hook privileges to create custom git hooks.
	// Custom git hooks can be used to perform arbitrary code execution on the host operating system.
	// This enables the users to access and modify this config file and the Gitea database and interrupt the Gitea service.
	// By modifying the Gitea database, users can gain Gitea administrator privileges.
	// It also enables them to access other resources available to the user on the operating system that is running the Gitea instance and perform arbitrary actions in the name of the Gitea OS user.
	// WARNING: This maybe harmful to you website or your operating system.
	// WARNING: Setting this to true does not change existing hooks in git repos; adjust it before if necessary.
	DisableGitHooks bool

	// Set to true to disable webhooks feature.
	DisableWebhooks bool

	// Comma separated list of character classes required to pass minimum complexity.
	// If left empty or no valid values are specified, there is no checking
	// Classes include "lower,upper,digit,spec"
	PasswordComplexity []string

	// Password Hash algorithm, either "argon2", "pbkdf2", "scrypt" or "bcrypt"
	PasswordHashAlgo string

	// Validate against https://haveibeenpwned.com/Passwords to see if a password has been exposed
	PasswordCheckPwn bool

	// Ignore access tokens sent in the "token" or "access_token" URL query parameter. Setting it to false is deprecated.
	DisableQueryAuthToken bool

	// On user registration, record the IP address and user agent of the user to help identify potential abuse.
	RecordUserSignupMetadata bool

	// Set the two-factor auth behavior.
	// Set to "enforced", to force users to enroll into Two-Factor Authentication, users without 2FA have no access to repositories via API or web.
	TwoFactorAuth string
}

func loadSecurityOptions(rootCfg ConfigProvider) securityOptions {
	opts := securityOptions{
		LoginRememberDays:          31,
		LoginRememberMe:            "checked",
		CookieRememberName:         "gitea_remember",
		ReverseProxyAuthUser:       "X-WEBAUTH-USER",
		ReverseProxyAuthEmail:      "X-WEBAUTH-EMAIL",
		ReverseProxyAuthFullName:   "X-WEBAUTH-FULLNAME",
		ReverseProxyLimit:          1,
		ReverseProxyTrustedProxies: []string{"127.0.0.0/8", "::1/128"},
		MinPasswordLength:          8,
		PasswordHashAlgo:           hash.DefaultHashAlgorithmName,
		PasswordComplexity:         []string{"off"},
		DisableGitHooks:            true,
		DisableQueryAuthToken:      true,
	}
	mustMapSetting(rootCfg, "security", &opts)
	return opts
}

var defaultSecurity = Security

func loadSecurityFrom(rootCfg ConfigProvider) {
	Security = defaultSecurity
	sec := rootCfg.Section("security")
	declareOptionsOf(sec, &struct {
		// Whether the installer is disabled (set to true to disable the installer)
		InstallLock bool // see HasInstallLock

		// Global secret key that will be used
		// This key is VERY IMPORTANT. If you lose it, the data encrypted by it (like 2FA secret) can't be decrypted anymore.
		SecretKey string

		// Alternative location to specify secret key, instead of this file; you cannot specify both this and SECRET_KEY, and must pick one
		// This key is VERY IMPORTANT. If you lose it, the data encrypted by it (like 2FA secret) can't be decrypted anymore.
		SecretKeyURI string `ini:"SECRET_KEY_URI" example:"file:/etc/gitea/secret_key"`

		// Secret used to validate communication within Gitea binary.
		InternalToken string

		// Alternative location to specify internal token, instead of this file; you cannot specify both this and INTERNAL_TOKEN, and must pick one
		InternalTokenURI string `ini:"INTERNAL_TOKEN_URI" example:"file:/etc/gitea/internal_token"`
	}{})
	opts := loadSecurityOptions(rootCfg)
	LogInRememberDays = opts.LoginRememberDays
	LogInRememberMe = opts.LoginRememberMe
	if !slices.Contains([]string{"never", "unchecked", "checked", "always"}, LogInRememberMe) {
		log.Fatal("Invalid LOGIN_REMEMBER_ME option: %s", LogInRememberMe)
	}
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
	RecordUserSignupMetadata = opts.RecordUserSignupMetadata

	// Ensure that the provided default hash algorithm is a valid hash algorithm
	var algorithm *hash.PasswordHashAlgorithm
	PasswordHashAlgo, algorithm = hash.SetDefaultPasswordHashAlgorithm(opts.PasswordHashAlgo)
	if algorithm == nil {
		log.Fatal("The provided password hash algorithm was invalid: %s", opts.PasswordHashAlgo)
	}

	mustMapSetting(rootCfg, "security", &Security)

	switch opts.TwoFactorAuth {
	case "":
	case "enforced":
		TwoFactorAuthEnforced = true
	default:
		log.Fatal("Invalid two-factor auth option: %s", opts.TwoFactorAuth)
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
