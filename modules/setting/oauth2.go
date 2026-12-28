// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"math"
	"path/filepath"
	"sync/atomic"

	"gitea.dev/modules/generate"
	"gitea.dev/modules/util"
)

// OAuth2UsernameType is enum describing the way gitea generates its 'username' from oauth2 data
type OAuth2UsernameType string

const (
	OAuth2UsernameUserid            OAuth2UsernameType = "userid"             // use user id (sub) field as gitea's username
	OAuth2UsernameNickname          OAuth2UsernameType = "nickname"           // use nickname field
	OAuth2UsernameEmail             OAuth2UsernameType = "email"              // use email field
	OAuth2UsernamePreferredUsername OAuth2UsernameType = "preferred_username" // use preferred_username field
)

// OAuth2AccountLinkingType is enum describing behaviour of linking with existing account
type OAuth2AccountLinkingType string

const (
	// OAuth2AccountLinkingDisabled error will be displayed if account exist
	OAuth2AccountLinkingDisabled OAuth2AccountLinkingType = "disabled"
	// OAuth2AccountLinkingLogin account linking login will be displayed if account exist
	OAuth2AccountLinkingLogin OAuth2AccountLinkingType = "login"
	// OAuth2AccountLinkingAuto account will be automatically linked if account exist
	OAuth2AccountLinkingAuto OAuth2AccountLinkingType = "auto"
)

// OAuth2Client settings
var OAuth2Client = struct {
	// Whether a new auto registered oauth2 user needs to confirm their email.
	// Do not include to use the REGISTER_EMAIL_CONFIRM setting from the `[service]` section.
	RegisterEmailConfirm bool `example:""`

	// Scopes for the openid connect oauth2 provider (separated by space, the openid scope is implicitly added).
	// Typical values are profile and email.
	// For more information about the possible values see https://openid.net/specs/openid-connect-core-1_0.html#ScopeClaims
	OpenIDConnectScopes []string `ini:"OPENID_CONNECT_SCOPES" delim:" "`

	// Also sign out of the OpenID Connect provider, if supported.
	OpenIDConnectLogout bool `ini:"OPENID_CONNECT_LOGOUT"`

	// Automatically create user accounts for new oauth2 users.
	EnableAutoRegistration bool

	// The source of the username for new oauth2 accounts:
	// userid = use the userid / sub attribute
	// nickname = use the nickname attribute
	// preferred_username = use the preferred_username attribute
	// email = use the username part of the email attribute
	// Note: `nickname`, `preferred_username` and `email` options will normalize input strings using the following criteria:
	// - diacritics are removed
	// - the characters in the set ['´`] are removed
	// - the characters in the set [\s~+] are replaced with "-"
	Username OAuth2UsernameType `enum:"userid,nickname,email,preferred_username"`

	// Update avatar if available from oauth2 provider.
	// Update will be performed on each login.
	UpdateAvatar bool

	// How to handle if an account / email already exists:
	// disabled = show an error
	// login = show an account linking login
	// auto = link directly with the account
	AccountLinking OAuth2AccountLinkingType `enum:"disabled,login,auto"`
}{
	OpenIDConnectLogout: true,
	Username:            OAuth2UsernameNickname,
	AccountLinking:      OAuth2AccountLinkingLogin,
}

var defaultOAuth2Client = OAuth2Client

func loadOAuth2ClientFrom(rootCfg ConfigProvider) {
	OAuth2Client = defaultOAuth2Client
	OAuth2Client.RegisterEmailConfirm = Service.RegisterEmailConfirm
	mustMapSetting(rootCfg, "oauth2_client", &OAuth2Client)
	OAuth2Client.OpenIDConnectScopes = util.SliceRemoveAll(OAuth2Client.OpenIDConnectScopes, "")
}

var OAuth2 = struct {
	// Enables OAuth2 provider
	Enabled bool

	// Algorithm used to sign OAuth2 tokens. Valid values: HS256, HS384, HS512, RS256, RS384, RS512, ES256, ES384, ES512, EdDSA
	JWTSigningAlgorithm string `ini:"JWT_SIGNING_ALGORITHM"`

	// Private key file path used to sign OAuth2 tokens. The path is relative to APP_DATA_PATH.
	// This setting is only needed if JWT_SIGNING_ALGORITHM is set to RS256, RS384, RS512, ES256, ES384 or ES512.
	// The file must contain a RSA or ECDSA private key in the PKCS8 format. If no key exists a 4096 bit key will be created for you.
	JWTSigningPrivateKeyFile string `ini:"JWT_SIGNING_PRIVATE_KEY_FILE"`

	// The "issuer" claim identifies the principal that issued the JWT.
	// Gitea 1.25 makes it default to "ROOT_URL without the last slash" to follow the standard.
	// If you have old logins from before 1.25, you may want to set it to the old (non-standard) value "ROOT_URL with the last slash".
	JWTClaimIssuer string `ini:"JWT_CLAIM_ISSUER"`

	// Lifetime of an OAuth2 access token in seconds
	AccessTokenExpirationTime int64

	// Lifetime of an OAuth2 refresh token in hours
	RefreshTokenExpirationTime int64

	// Allow OAuth2 applications to use the device authorization flow.
	EnableDeviceFlow bool

	// Seconds allowed for a user to enter the code and approve the device.
	DeviceFlowExpirationTime int64

	// Check if refresh token got already used
	InvalidateRefreshTokens bool

	// Maximum length of oauth2 token/cookie stored on server
	MaxTokenLength int

	// Pre-register OAuth2 applications for some universally useful services
	// * https://github.com/hickford/git-credential-oauth
	// * https://github.com/git-ecosystem/git-credential-manager
	// * https://gitea.com/gitea/cli
	// * Gitea App (the official Gitea mobile app)
	// * https://gitea.com/gitea/gitea-vscode
	DefaultApplications []string

	// By default, OAuth2 applications can only use "http" and "https" as their redirect URI schemes.
	// If you need to use other schemes (e.g. for desktop applications), you can specify them here as a comma-separated list.
	// For example: set "my-scheme, com.example.app" to support "my-scheme://..." and "com.example.app://..." redirect URIs.
	CustomSchemes []string
}{
	Enabled:                    true,
	AccessTokenExpirationTime:  3600,
	RefreshTokenExpirationTime: 730,
	EnableDeviceFlow:           true,
	DeviceFlowExpirationTime:   600,
	InvalidateRefreshTokens:    false,
	JWTSigningAlgorithm:        "RS256",
	JWTSigningPrivateKeyFile:   "jwt/private.pem",
	MaxTokenLength:             math.MaxInt16,
	DefaultApplications:        []string{"git-credential-oauth", "git-credential-manager", "gitea-cli", "gitea-app", "gitea-vscode"},
}

var defaultOAuth2 = OAuth2

func loadOAuth2From(rootCfg ConfigProvider) {
	OAuth2 = defaultOAuth2
	sec := rootCfg.Section("oauth2")
	mustMapSetting(rootCfg, "oauth2", &OAuth2)
	declareOptionsOf(sec, &struct {
		// OAuth2 authentication secret for access and refresh tokens, change this yourself to a unique string. CLI generate option is helpful in this case. https://docs.gitea.io/en-us/command-line/#generate
		// This setting is only needed if JWT_SIGNING_ALGORITHM is set to HS256, HS384 or HS512.
		JWTSecret string `ini:"JWT_SECRET"`

		// Alternative location to specify OAuth2 authentication secret. You cannot specify both this and JWT_SECRET, and must pick one
		JWTSecretURI string `ini:"JWT_SECRET_URI" example:"file:/etc/gitea/oauth2_jwt_secret"`
	}{})

	if sec.HasKey("DEFAULT_APPLICATIONS") && sec.Key("DEFAULT_APPLICATIONS").String() == "" {
		OAuth2.DefaultApplications = nil
	}
	for i, name := range OAuth2.DefaultApplications {
		if name == "tea" { // tea was renamed to gitea-cli, which kept its OAuth2 client ID
			OAuth2.DefaultApplications[i] = "gitea-cli"
		}
	}

	if !filepath.IsAbs(OAuth2.JWTSigningPrivateKeyFile) {
		OAuth2.JWTSigningPrivateKeyFile = filepath.Join(AppDataPath, OAuth2.JWTSigningPrivateKeyFile)
	}
}

var generalSigningSecret atomic.Pointer[[]byte]

func GetGeneralTokenSigningSecret() []byte {
	old := generalSigningSecret.Load()
	if old == nil || len(*old) == 0 {
		jwtSecret, _ := generate.NewJwtSecretWithBase64()
		if generalSigningSecret.CompareAndSwap(old, &jwtSecret) {
			return jwtSecret
		}
		return *generalSigningSecret.Load()
	}
	return *old
}
