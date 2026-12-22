// Copyright 2014 The Gogs Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package forms

import "gitea.dev/modules/web/middleware"

// AuthenticationForm form for authentication
type AuthenticationForm struct {
	middleware.FormDefaultValidator
	Type            int    `binding:"Range(2,7)"`
	Name            string `binding:"TrimSpace;Required;MaxSize(30)"`
	TwoFactorPolicy string `binding:"TrimSpace"`
	IsActive        bool
	IsSyncEnabled   bool

	// LDAP
	Host                  string `binding:"TrimSpace"`
	Port                  int
	BindDN                string `binding:"TrimSpace"`
	BindPassword          string
	UserBase              string `binding:"TrimSpace"`
	UserDN                string `binding:"TrimSpace"`
	AttributeUsername     string `binding:"TrimSpace"`
	AttributeName         string `binding:"TrimSpace"`
	AttributeSurname      string `binding:"TrimSpace"`
	AttributeMail         string `binding:"TrimSpace"`
	AttributeSSHPublicKey string `binding:"TrimSpace"`
	AttributeAvatar       string `binding:"TrimSpace"`
	SSHKeysAreVerified    bool
	AttributesInBind      bool
	UsePagedSearch        bool
	SearchPageSize        int
	Filter                string `binding:"TrimSpace"`
	AdminFilter           string `binding:"TrimSpace"`
	GroupsEnabled         bool
	GroupDN               string `binding:"TrimSpace"`
	GroupFilter           string `binding:"TrimSpace"`
	GroupMemberUID        string `binding:"TrimSpace"`
	UserUID               string `binding:"TrimSpace"`
	RestrictedFilter      string `binding:"TrimSpace"`
	AllowDeactivateAll    bool
	GroupTeamMap          string `binding:"TrimSpace;ValidGroupTeamMap"`
	GroupTeamMapRemoval   bool

	// SMTP
	SMTPAuth         string `binding:"TrimSpace"`
	SMTPHost         string `binding:"TrimSpace"`
	SMTPPort         int
	AllowedDomains   string `binding:"TrimSpace"`
	SecurityProtocol int    `binding:"Range(0,2)"`
	TLS              bool
	SkipVerify       bool
	HeloHostname     string `binding:"TrimSpace"`
	DisableHelo      bool
	ForceSMTPS       bool

	// PAM
	PAMServiceName string `binding:"TrimSpace"`
	PAMEmailDomain string `binding:"TrimSpace"`

	// Oauth2 & OIDC
	Oauth2Provider                string `binding:"TrimSpace"`
	Oauth2Key                     string `binding:"TrimSpace"`
	Oauth2Secret                  string
	OpenIDConnectAutoDiscoveryURL string `binding:"TrimSpace"`
	Oauth2UseCustomURL            bool
	Oauth2TokenURL                string `binding:"TrimSpace"`
	Oauth2AuthURL                 string `binding:"TrimSpace"`
	Oauth2ProfileURL              string `binding:"TrimSpace"`
	Oauth2EmailURL                string `binding:"TrimSpace"`
	Oauth2IconURL                 string `binding:"TrimSpace"`
	Oauth2Tenant                  string `binding:"TrimSpace"`
	Oauth2Scopes                  string `binding:"TrimSpace"`
	Oauth2RequiredClaimName       string `binding:"TrimSpace"`
	Oauth2RequiredClaimValue      string `binding:"TrimSpace"`
	Oauth2GroupClaimName          string `binding:"TrimSpace"`
	Oauth2AdminGroup              string `binding:"TrimSpace"`
	Oauth2RestrictedGroup         string `binding:"TrimSpace"`
	Oauth2GroupTeamMap            string `binding:"TrimSpace;ValidGroupTeamMap"`
	Oauth2GroupTeamMapRemoval     bool
	Oauth2SSHPublicKeyClaimName   string `binding:"TrimSpace"`
	Oauth2FullNameClaimName       string `binding:"TrimSpace"`
	OpenIDConnectExternalIDClaim  string `binding:"TrimSpace"`

	// SSPI
	SSPIAutoCreateUsers      bool
	SSPIAutoActivateUsers    bool
	SSPIStripDomainNames     bool
	SSPISeparatorReplacement string `binding:"TrimSpace;AlphaDashDot;MaxSize(5)"`
	SSPIDefaultLanguage      string `binding:"TrimSpace"`
}
