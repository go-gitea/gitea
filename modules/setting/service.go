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

	// Time limit to confirm account/email registration
	ActiveCodeLives int `ini:"ACTIVE_CODE_LIVE_MINUTES"`

	// Time limit to perform the reset of a forgotten password
	ResetPwdCodeLives    int  `ini:"RESET_PASSWD_CODE_LIVE_MINUTES"`
	RegisterEmailConfirm bool `ini:"-"` // also needs the mail service

	// Whether a new user needs to be confirmed manually after registration. (Requires `REGISTER_EMAIL_CONFIRM` to be disabled.)
	RegisterManualConfirm bool
	EmailDomainAllowList  []glob.Glob `ini:"-"`
	EmailDomainBlockList  []glob.Glob `ini:"-"`

	// Disallow registration, only allow admins to create accounts.
	DisableRegistration bool

	// Allow registration only using gitea itself, it works only when DISABLE_REGISTRATION is false
	AllowOnlyInternalRegistration bool

	// Allow registration only using third-party services, it works only when DISABLE_REGISTRATION is false
	AllowOnlyExternalRegistration bool
	ShowRegistrationButton        bool `ini:"-"`

	// This setting enables gitea to be signed in with HTTP BASIC Authentication using the user's password
	// If you set this to false you will not be able to access the tokens endpoints on the API with your password
	// Please note that setting this to false will not disable OAuth Basic or Basic authentication using a token
	EnableBasicAuth bool `ini:"ENABLE_BASIC_AUTHENTICATION"`

	// Show the password sign-in form (for password-based login), otherwise, only show OAuth2 or passkey login methods if they are enabled.
	// If you set it to false, maybe it also needs to set ENABLE_BASIC_AUTHENTICATION to false to completely disable password-based authentication.
	EnablePasswordSignInForm bool `ini:"ENABLE_PASSWORD_SIGNIN_FORM"`

	// Allow users to sign-in with a passkey
	EnablePasskeyAuth bool `ini:"ENABLE_PASSKEY_AUTHENTICATION"`

	// Reverse proxy authentication for the web interface, Git over HTTP, Git LFS and the package registry.
	// Gitea must only be reachable through the proxy, which must set or remove the authentication headers on every request.
	EnableReverseProxyAuth bool `ini:"ENABLE_REVERSE_PROXY_AUTHENTICATION"`

	// Reverse proxy authentication for the REST API under /api/v1.
	EnableReverseProxyAuthAPI      bool `ini:"ENABLE_REVERSE_PROXY_AUTHENTICATION_API"`
	EnableReverseProxyAutoRegister bool `ini:"ENABLE_REVERSE_PROXY_AUTO_REGISTRATION"`
	EnableReverseProxyEmail        bool
	EnableReverseProxyFullName     bool

	// Enable captcha validation for registration
	EnableCaptcha bool

	// Enable this to require captcha validation for login
	RequireCaptchaForLogin             bool
	RequireExternalRegistrationCaptcha bool `ini:"-"`

	// Require a password when registering through an external login source
	RequireExternalRegistrationPassword bool

	// Type of captcha you want to use. Options: image, recaptcha, hcaptcha, mcaptcha, cfturnstile.
	CaptchaType string `enum:"image,recaptcha,hcaptcha,mcaptcha,cfturnstile"`

	// Change this to use recaptcha.net or other recaptcha service
	RecaptchaURL string

	// Enable recaptcha to use Google's recaptcha service
	// Go to https://www.google.com/recaptcha/admin to sign up for a key
	RecaptchaSecret  string
	RecaptchaSitekey string

	// For hCaptcha, create an account at https://accounts.hcaptcha.com/login to get your keys
	HcaptchaSecret  string
	HcaptchaSitekey string

	// Change this to use demo.mcaptcha.org or your self-hosted mcaptcha.org instance.
	McaptchaURL string

	// Go to your configured mCaptcha instance and register a sitekey
	// and use your account's secret.
	McaptchaSecret  string
	McaptchaSitekey string

	// Go to https://dash.cloudflare.com/?to=/:account/turnstile to sign up for a key
	CfTurnstileSitekey string
	CfTurnstileSecret  string

	// Default value for KeepEmailPrivate
	// Each new user will get the value of this setting copied into their profile
	DefaultKeepEmailPrivate bool

	// Force all users' activity to "public" or "private", overwriting their "Hide Activity" setting
	ForceUserActivityVisibility string `enum:"public,private"`

	// Default value for AllowCreateOrganization
	// Every new user will have rights set to create organizations depending on this setting
	DefaultAllowCreateOrganization bool

	// Default value for IsRestricted
	// Every new user will have restricted permissions depending on this setting
	DefaultUserIsRestricted bool

	// Default value for DefaultOrgMemberVisible
	// True will make the membership of the users visible when added to the organisation
	DefaultOrgMemberVisible bool

	// Default value for EnableDependencies
	// Repositories will use dependencies by default depending on this setting
	DefaultEnableDependencies bool

	// Dependencies can be added from any repository where the user is granted access or only from the current repository depending on this setting.
	AllowCrossRepositoryDependencies bool

	// Default map service. No external API support has been included. A service has to allow
	// searching using URL parameters, the location will be appended to the URL as escaped query parameter.
	// Disabled by default, some example values are:
	// - OpenStreetMap: https://www.openstreetmap.org/search?query=
	// - Google Maps: https://www.google.com/maps/place/
	// - MapQuest: https://www.mapquest.com/search/
	// - Bing Maps: https://www.bing.com/maps?where1=
	UserLocationMapURL string

	// Enable heatmap on users profiles.
	EnableUserHeatmap bool

	// Enable Timetracking
	EnableTimetracking bool

	// Default value for EnableTimetracking
	// Repositories will use timetracking by default depending on this setting
	DefaultEnableTimetracking bool

	// Default value for AllowOnlyContributorsToTrackTime
	// Only users with write permissions can track time if this is true
	DefaultAllowOnlyContributorsToTrackTime bool

	// Value for the domain part of the user's email address in the git log if user
	// has set KeepEmailPrivate to true. The user's email will be replaced with a
	// concatenation of the user name in lower case, "@" and NO_REPLY_ADDRESS. Default
	// value is "noreply." + the domain part of ROOT_URL
	NoReplyAddress string `example:""`

	// Show milestones dashboard page - a view of all the user's milestones
	ShowMilestonesDashboardPage   bool
	RequireSignInViewStrict       bool `ini:"-"`
	BlockAnonymousAccessExpensive bool `ini:"-"`
	EnableNotifyMail              bool `ini:"-"` // also needs the mail service

	// Default value for AutoWatchNewRepos
	// When adding a repo to a team or creating a new repo all team members will watch the
	// repo automatically if enabled
	AutoWatchNewRepos bool

	// Default value for AutoWatchOnChanges
	// Make the user watch a repository When they commit for the first time
	AutoWatchOnChanges bool

	// Minimum amount of time a user must exist before comments are kept when the user is deleted.
	UserDeleteWithCommentsMaxTime time.Duration `zero:"allowed"`

	// Valid site url schemes for user profiles
	ValidSiteURLSchemes []string

	// Explore page settings
	Explore struct {
		RequireSigninView bool `ini:"-"`

		// Disable the users explore page.
		DisableUsersPage bool `ini:"DISABLE_USERS_PAGE"`

		// Disable the organizations explore page.
		DisableOrganizationsPage bool `ini:"DISABLE_ORGANIZATIONS_PAGE"`

		// Disable the code explore page.
		DisableCodePage bool `ini:"DISABLE_CODE_PAGE"`
	} `ini:"-"`
	QoS struct {
		// Enable request quality of service and overload protection.
		Enabled bool

		// The maximum number of concurrent requests that the server will
		// process before enqueueing new requests. Default is "CpuNum * 4".
		MaxInFlightRequests int `ini:"MAX_INFLIGHT" example:""`

		// The maximum number of requests that can be enqueued before new
		// requests will be dropped.
		MaxWaitingRequests int `ini:"MAX_WAITING"`

		// Target maximum wait time a request may be enqueued for. Requests
		// that are enqueued for less than this amount of time will not be
		// dropped. When wait times exceed this amount, a portion of requests
		// will be dropped until wait times have decreased below this amount.
		TargetWaitTime time.Duration `zero:"allowed"`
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
	// Whether a new user needs to confirm their email when registering.
	RegisterEmailConfirm bool

	// List of domain names that are allowed to be used to register on a Gitea instance, wildcard is supported
	// eg: gitea.io,example.com,*.mydomain.com
	EmailDomainAllowlist []string

	// Comma-separated list of domain names that are not allowed to be used to register on a Gitea instance, wildcard is supported
	EmailDomainBlocklist []string

	// User must sign in to view anything.
	// It could be set to "expensive" to block anonymous users accessing some pages which consume a lot of resources,
	// for example: block anonymous AI crawlers from accessing repo code pages.
	// The "expensive" mode is experimental and subject to change.
	RequireSigninView string // bool or "expensive"

	// Mail notification
	EnableNotifyMail bool // see loadNotifyMailFrom

	// Require captcha validation when registering through an external login source, defaults to the value of ENABLE_CAPTCHA
	RequireExternalRegistrationCaptcha optional.Option[bool]

	// Either "public", "limited" or "private", defaults to the first one of ALLOWED_USER_VISIBILITY_MODES
	// Limited is for users visible only to signed users
	// Private is for users visible only to members of their organizations
	// Public is for users visible for everyone
	DefaultUserVisibility string

	// Set which visibility modes a user can have
	AllowedUserVisibilityModes []string

	// Either "public", "limited" or "private"
	// Limited is for organizations visible only to signed users
	// Private is for organizations visible only to members of the organization
	// Public is for organizations visible to everyone
	DefaultOrgVisibility string `enum:"public,limited,private"`

	// Either "public", "limited" or "private"
	// Sets the default visibility for newly created teams within an organization
	DefaultTeamVisibility string `enum:"public,limited,private"`

	// Show Registration button, defaults to true only if both DISABLE_REGISTRATION and ALLOW_ONLY_EXTERNAL_REGISTRATION are false
	ShowRegistrationButton optional.Option[bool]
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

func compileEmailGlobList(patterns []string) (globs []glob.Glob) {
	for _, s := range patterns {
		if g, err := glob.Compile(s); err == nil {
			globs = append(globs, g)
		} else {
			LogStartupProblem(1, log.ERROR, "Skip invalid email allow/block list expression %q: %v", s, err)
		}
	}
	return globs
}

func loadServiceFrom(rootCfg ConfigProvider) {
	sec := rootCfg.Section("service")
	Service = defaultServiceSettings()
	mustMapSetting(rootCfg, "service", &Service)
	opts := serviceOptions{
		RequireSigninView:          "false",
		AllowedUserVisibilityModes: []string{"public", "limited", "private"},
		DefaultOrgVisibility:       "public",
		DefaultTeamVisibility:      "private",
	}
	mustMapSetting(rootCfg, "service", &opts)

	if Service.AllowOnlyExternalRegistration && Service.AllowOnlyInternalRegistration {
		LogStartupProblem(1, log.WARN, "ALLOW_ONLY_INTERNAL_REGISTRATION and ALLOW_ONLY_EXTERNAL_REGISTRATION are true - disabling registration")
		Service.DisableRegistration = true
	}
	if opts.RegisterEmailConfirm {
		Service.RegisterManualConfirm = false
	}
	deprecatedSetting(rootCfg, "service", "EMAIL_DOMAIN_WHITELIST", "service", "EMAIL_DOMAIN_ALLOWLIST")
	Service.EmailDomainAllowList = compileEmailGlobList(append(sec.Key("EMAIL_DOMAIN_WHITELIST").Strings(","), opts.EmailDomainAllowlist...))
	Service.EmailDomainBlockList = compileEmailGlobList(opts.EmailDomainBlocklist)
	Service.ShowRegistrationButton = opts.ShowRegistrationButton.ValueOrDefault(!(Service.DisableRegistration || Service.AllowOnlyExternalRegistration))

	// boolean values are considered as "strict"
	var err error
	Service.RequireSignInViewStrict, err = parseConfigBool(opts.RequireSigninView)
	if s := opts.RequireSigninView; err != nil {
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
	exploreOpts := struct {
		// Only allow signed in users to view the explore pages.
		RequireSigninView string
	}{"false"}
	mustMapSetting(rootCfg, "service.explore", &exploreOpts)
	Service.Explore.RequireSigninView, _ = parseConfigBool(exploreOpts.RequireSigninView)
}
