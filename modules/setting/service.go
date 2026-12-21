// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"runtime"
	"strings"
	"time"

	"gitea.dev/modules/glob"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/structs"
)

// enumerates all the types of captchas
const (
	ImageCaptcha = "image"
	ReCaptcha    = "recaptcha"
	HCaptcha     = "hcaptcha"
	MCaptcha     = "mcaptcha"
	CfTurnstile  = "cfturnstile"
)

type serviceSettings struct {
	DefaultUserVisibilityMode       structs.VisibleType `ini:"-"`
	AllowedUserVisibilityModesSlice AllowedVisibility   `ini:"-"`
	DefaultOrgVisibilityMode        structs.VisibleType `ini:"-"`
	DefaultTeamVisibilityMode       structs.VisibleType `ini:"-"`
	ActiveCodeLives                 int                 `ini:"ACTIVE_CODE_LIVE_MINUTES"`
	ResetPwdCodeLives               int                 `ini:"RESET_PASSWD_CODE_LIVE_MINUTES"`
	RegisterEmailConfirm            bool                `ini:"-"` // also needs the mail service
	RegisterManualConfirm           bool
	EmailDomainAllowList            []glob.Glob `ini:"-"`
	EmailDomainBlockList            []glob.Glob `ini:"-"`
	DisableRegistration             bool
	AllowOnlyInternalRegistration   bool
	AllowOnlyExternalRegistration   bool
	ShowRegistrationButton          bool `ini:"-"`
	EnablePasswordSignInForm        bool `ini:"ENABLE_PASSWORD_SIGNIN_FORM"`
	ShowMilestonesDashboardPage     bool
	RequireSignInViewStrict         bool `ini:"-"`
	BlockAnonymousAccessExpensive   bool `ini:"-"`
	EnableNotifyMail                bool `ini:"-"` // also needs the mail service
	EnableBasicAuth                 bool `ini:"ENABLE_BASIC_AUTHENTICATION"`
	EnablePasskeyAuth               bool `ini:"ENABLE_PASSKEY_AUTHENTICATION"`
	EnableReverseProxyAuth          bool `ini:"ENABLE_REVERSE_PROXY_AUTHENTICATION"`
	EnableReverseProxyAuthAPI       bool `ini:"ENABLE_REVERSE_PROXY_AUTHENTICATION_API"`
	EnableReverseProxyAutoRegister  bool `ini:"ENABLE_REVERSE_PROXY_AUTO_REGISTRATION"`
	EnableReverseProxyEmail         bool
	EnableReverseProxyFullName      bool

	EnableCaptcha                       bool
	RequireCaptchaForLogin              bool
	RequireExternalRegistrationCaptcha  bool `ini:"-"`
	RequireExternalRegistrationPassword bool
	CaptchaType                         string
	RecaptchaSecret                     string
	RecaptchaSitekey                    string
	RecaptchaURL                        string `ini:"RECAPTCHA_URL"`
	CfTurnstileSecret                   string
	CfTurnstileSitekey                  string
	HcaptchaSecret                      string
	HcaptchaSitekey                     string
	McaptchaSecret                      string
	McaptchaSitekey                     string
	McaptchaURL                         string `ini:"MCAPTCHA_URL"`

	DefaultKeepEmailPrivate                 bool
	ForceUserActivityVisibility             string `enum:"public,private"`
	DefaultAllowCreateOrganization          bool
	DefaultUserIsRestricted                 bool
	EnableTimetracking                      bool
	DefaultEnableTimetracking               bool
	DefaultEnableDependencies               bool
	AllowCrossRepositoryDependencies        bool
	DefaultAllowOnlyContributorsToTrackTime bool
	NoReplyAddress                          string
	UserLocationMapURL                      string `ini:"USER_LOCATION_MAP_URL"`
	EnableUserHeatmap                       bool
	AutoWatchNewRepos                       bool
	AutoWatchOnChanges                      bool
	DefaultOrgMemberVisible                 bool
	UserDeleteWithCommentsMaxTime           time.Duration `zero:"allowed"`
	ValidSiteURLSchemes                     []string      `ini:"VALID_SITE_URL_SCHEMES"`

	// Explore page settings
	Explore struct {
		RequireSigninView        bool `ini:"-"`
		DisableUsersPage         bool `ini:"DISABLE_USERS_PAGE"`
		DisableOrganizationsPage bool `ini:"DISABLE_ORGANIZATIONS_PAGE"`
		DisableCodePage          bool `ini:"DISABLE_CODE_PAGE"`
	} `ini:"-"`

	QoS struct {
		Enabled             bool
		MaxInFlightRequests int           `ini:"MAX_INFLIGHT"`
		MaxWaitingRequests  int           `ini:"MAX_WAITING"`
		TargetWaitTime      time.Duration `zero:"allowed"`
	} `ini:"qos"`
}

// Service settings
var Service = serviceSettings{
	AllowedUserVisibilityModesSlice: []bool{true, true, true},
}

func defaultServiceSettings() serviceSettings {
	s := serviceSettings{
		ActiveCodeLives:                         180,
		ResetPwdCodeLives:                       180,
		DisableRegistration:                     true,
		EnablePasswordSignInForm:                true,
		ShowMilestonesDashboardPage:             true,
		EnableBasicAuth:                         true,
		EnablePasskeyAuth:                       true,
		CaptchaType:                             ImageCaptcha,
		RecaptchaURL:                            "https://www.google.com/recaptcha/",
		McaptchaURL:                             "https://demo.mcaptcha.org/",
		DefaultAllowCreateOrganization:          true,
		EnableTimetracking:                      true,
		DefaultEnableTimetracking:               true,
		DefaultEnableDependencies:               true,
		AllowCrossRepositoryDependencies:        true,
		DefaultAllowOnlyContributorsToTrackTime: true,
		NoReplyAddress:                          "noreply." + AppDomain,
		EnableUserHeatmap:                       true,
		AutoWatchNewRepos:                       true,
		ValidSiteURLSchemes:                     []string{"http", "https"},
	}
	s.QoS.MaxInFlightRequests = 4 * runtime.NumCPU()
	s.QoS.MaxWaitingRequests = 100
	s.QoS.TargetWaitTime = 250 * time.Millisecond
	return s
}

// serviceOptions are the options which need more than copying the value to serviceSettings
type serviceOptions struct {
	RegisterEmailConfirm               bool
	ShowRegistrationButton             optional.Option[bool]
	RequireExternalRegistrationCaptcha optional.Option[bool]
	RequireSigninView                  string // bool or "expensive"
	AllowedUserVisibilityModes         []string
	DefaultUserVisibility              string
	DefaultOrgVisibility               string `enum:"public,limited,private"`
	DefaultTeamVisibility              string `enum:"public,limited,private"`
}

// AllowedVisibility store in a 3 item bool array what is allowed
type AllowedVisibility []bool

// IsAllowedVisibility check if a AllowedVisibility allow a specific VisibleType
func (a AllowedVisibility) IsAllowedVisibility(t structs.VisibleType) bool {
	if int(t) >= len(a) {
		return false
	}
	return a[t]
}

// ToVisibleTypeSlice convert a AllowedVisibility into a VisibleType slice
func (a AllowedVisibility) ToVisibleTypeSlice() (result []structs.VisibleType) {
	for i, v := range a {
		if v {
			result = append(result, structs.VisibleType(i))
		}
	}
	return result
}

func CompileEmailGlobList(sec ConfigSection, keys ...string) (globs []glob.Glob) {
	for _, key := range keys {
		list := sec.Key(key).Strings(",")
		for _, s := range list {
			if g, err := glob.Compile(s); err == nil {
				globs = append(globs, g)
			} else {
				LogStartupProblem(1, log.ERROR, "Skip invalid email allow/block list expression %q: %v", s, err)
			}
		}
	}
	return globs
}

func loadServiceFrom(rootCfg ConfigProvider) {
	sec := rootCfg.Section("service")
	// these are set by loadMailsFrom
	registerEmailConfirm, enableNotifyMail := Service.RegisterEmailConfirm, Service.EnableNotifyMail
	Service = defaultServiceSettings()
	Service.RegisterEmailConfirm, Service.EnableNotifyMail = registerEmailConfirm, enableNotifyMail
	mustMapSetting(rootCfg, "service", &Service)
	opts := serviceOptions{DefaultOrgVisibility: "public", DefaultTeamVisibility: "private"}
	mustMapSetting(rootCfg, "service", &opts)

	if Service.AllowOnlyExternalRegistration && Service.AllowOnlyInternalRegistration {
		LogStartupProblem(1, log.WARN, "ALLOW_ONLY_INTERNAL_REGISTRATION and ALLOW_ONLY_EXTERNAL_REGISTRATION are true - disabling registration")
		Service.DisableRegistration = true
	}
	if opts.RegisterEmailConfirm {
		Service.RegisterManualConfirm = false
	}
	if sec.HasKey("EMAIL_DOMAIN_WHITELIST") {
		deprecatedSetting(rootCfg, "service", "EMAIL_DOMAIN_WHITELIST", "service", "EMAIL_DOMAIN_ALLOWLIST")
	}
	Service.EmailDomainAllowList = CompileEmailGlobList(sec, "EMAIL_DOMAIN_WHITELIST", "EMAIL_DOMAIN_ALLOWLIST")
	Service.EmailDomainBlockList = CompileEmailGlobList(sec, "EMAIL_DOMAIN_BLOCKLIST")
	Service.ShowRegistrationButton = opts.ShowRegistrationButton.ValueOrDefault(!(Service.DisableRegistration || Service.AllowOnlyExternalRegistration))

	// boolean values are considered as "strict"
	var err error
	Service.RequireSignInViewStrict, err = parseConfigBool(opts.RequireSigninView)
	if s := opts.RequireSigninView; err != nil && s != "" {
		// non-boolean value only supports "expensive" at the moment
		Service.BlockAnonymousAccessExpensive = s == "expensive"
		if !Service.BlockAnonymousAccessExpensive {
			log.Fatal("Invalid config option: REQUIRE_SIGNIN_VIEW = %s", s)
		}
	}

	Service.RequireExternalRegistrationCaptcha = opts.RequireExternalRegistrationCaptcha.ValueOrDefault(Service.EnableCaptcha)
	Service.DefaultEnableTimetracking = Service.EnableTimetracking && Service.DefaultEnableTimetracking

	Service.AllowedUserVisibilityModesSlice = AllowedVisibility{false, false, false}
	var allowedUserVisibilityModes []structs.VisibilityString
	for _, allowedMode := range opts.AllowedUserVisibilityModes {
		if tp, ok := structs.VisibilityModes[structs.VisibilityString(allowedMode)]; ok { // remove unsupported modes
			allowedUserVisibilityModes = append(allowedUserVisibilityModes, structs.VisibilityString(allowedMode))
			Service.AllowedUserVisibilityModesSlice[tp] = true
		} else {
			LogStartupProblem(1, log.WARN, "ALLOWED_USER_VISIBILITY_MODES %s is unsupported", allowedMode)
		}
	}
	if len(allowedUserVisibilityModes) == 0 {
		allowedUserVisibilityModes = []structs.VisibilityString{structs.VisibilityStringPublic, structs.VisibilityStringLimited, structs.VisibilityStringPrivate}
		Service.AllowedUserVisibilityModesSlice = AllowedVisibility{true, true, true}
	}

	defaultUserVisibility := structs.VisibilityString(opts.DefaultUserVisibility)
	if defaultUserVisibility == "" {
		defaultUserVisibility = allowedUserVisibilityModes[0]
	} else if vt, ok := structs.VisibilityModes[defaultUserVisibility]; !ok || !Service.AllowedUserVisibilityModesSlice[vt] {
		LogStartupProblem(1, log.WARN, "DEFAULT_USER_VISIBILITY %s is wrong or not in ALLOWED_USER_VISIBILITY_MODES, using first allowed", defaultUserVisibility)
		defaultUserVisibility = allowedUserVisibilityModes[0]
	}
	Service.DefaultUserVisibilityMode = structs.VisibilityModes[defaultUserVisibility]

	Service.DefaultOrgVisibilityMode = structs.VisibilityModes[structs.VisibilityString(opts.DefaultOrgVisibility)]
	Service.DefaultTeamVisibilityMode = structs.VisibilityModes[structs.VisibilityString(opts.DefaultTeamVisibility)]

	schemes := make([]string, 0, len(Service.ValidSiteURLSchemes))
	for _, scheme := range Service.ValidSiteURLSchemes {
		scheme = strings.ToLower(strings.TrimSpace(scheme))
		if scheme != "" {
			schemes = append(schemes, scheme)
		}
	}
	Service.ValidSiteURLSchemes = schemes

	mustMapSetting(rootCfg, "service.explore", &Service.Explore)
	// it inherits the option of [service], where "expensive" is also valid
	Service.Explore.RequireSigninView, _ = rootCfg.Section("service.explore").Key("REQUIRE_SIGNIN_VIEW").Bool()
}
