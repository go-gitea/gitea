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
	RegisterEmailConfirm   bool
	OpenIDConnectScopes    []string `ini:"OPENID_CONNECT_SCOPES" delim:" "`
	OpenIDConnectLogout    bool     `ini:"OPENID_CONNECT_LOGOUT"`
	EnableAutoRegistration bool
	Username               OAuth2UsernameType `enum:"userid,nickname,email,preferred_username"`
	UpdateAvatar           bool
	AccountLinking         OAuth2AccountLinkingType `enum:"disabled,login,auto"`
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
	Enabled                    bool
	AccessTokenExpirationTime  int64
	RefreshTokenExpirationTime int64
	EnableDeviceFlow           bool
	DeviceFlowExpirationTime   int64
	InvalidateRefreshTokens    bool
	JWTSigningAlgorithm        string `ini:"JWT_SIGNING_ALGORITHM"`
	JWTSigningPrivateKeyFile   string `ini:"JWT_SIGNING_PRIVATE_KEY_FILE"`
	JWTClaimIssuer             string `ini:"JWT_CLAIM_ISSUER"`
	MaxTokenLength             int
	DefaultApplications        []string
	CustomSchemes              []string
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
