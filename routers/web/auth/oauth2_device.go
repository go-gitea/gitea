// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	stdctx "context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	audit_model "gitea.dev/models/audit"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/httplib"
	"gitea.dev/modules/log"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/services/audit"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
	"gitea.dev/services/oauth2_provider"
)

const (
	tplDeviceAuthorization      templates.TplName = "user/auth/device"
	tplDeviceAuthorizationPanel templates.TplName = "user/auth/device_panel"
)

// User code guessing: a signed-in user may enter this many unknown or expired user codes
// within the window, counted from the last failure. RFC 8628 section 5.1 asks for a limit.
var (
	DeviceUserCodeMaxFailures               = 10
	DeviceUserCodeFailureWindowSecond int64 = 15 * 60
)

func deviceUserCodeFailureCacheKey(userID int64) string {
	return "oauth2_device_user_code_failures:" + strconv.FormatInt(userID, 10)
}

func deviceUserCodeFailures(userID int64) int {
	val, _ := cache.GetCache().Get(deviceUserCodeFailureCacheKey(userID))
	failures, _ := strconv.Atoi(val)
	return failures
}

// recordDeviceUserCodeFailure counts a failed attempt. A successful attempt does not reset the
// count, because anyone can create valid user codes and could otherwise interleave them.
func recordDeviceUserCodeFailure(userID int64) {
	failures := deviceUserCodeFailures(userID) + 1
	if err := cache.GetCache().Put(deviceUserCodeFailureCacheKey(userID), strconv.Itoa(failures), DeviceUserCodeFailureWindowSecond); err != nil {
		log.Error("Unable to record a failed device user code attempt: %v", err)
	}
}

// loadPublicOAuth2App loads the client and rejects it unless it is a public client that has the
// device flow enabled. Public clients are the only client type RFC 8628 allows to run the device flow.
func loadPublicOAuth2App(ctx *context.Context, clientID string) *auth_model.OAuth2Application {
	app, err := auth_model.GetOAuth2ApplicationByClientID(ctx, clientID)
	if err != nil {
		handleAccessTokenError(ctx, oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeInvalidClient,
			ErrorDescription: fmt.Sprintf("cannot load client with client id: %q", clientID),
		})
		return nil
	}
	if app.ConfidentialClient {
		handleAccessTokenError(ctx, oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeUnauthorizedClient,
			ErrorDescription: "device authorization is only supported for public clients",
		})
		return nil
	}
	if !app.EnableDeviceFlow {
		handleAccessTokenError(ctx, oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeUnauthorizedClient,
			ErrorDescription: "device authorization is not enabled for this client",
		})
		return nil
	}
	return app
}

// DeviceAuthorizationOAuth issues a device code to a public OAuth client.
func DeviceAuthorizationOAuth(ctx *context.Context) {
	form := web.GetForm[*forms.DeviceAuthorizationForm](ctx)
	app := loadPublicOAuth2App(ctx, form.ClientID)
	if app == nil {
		return
	}

	// the cap on pending authorizations is per requester, so it must not include the client port
	scope := oauth2_provider.NormalizeGrantScope(form.Scope)
	deviceAuthorization, deviceCode, err := auth_model.CreateOAuth2DeviceAuthorization(ctx, app, scope, httplib.RemoteHost(ctx.Req))
	if err != nil {
		if errors.Is(err, auth_model.ErrOAuth2DeviceAuthorizationLimitReached) {
			handleAccessTokenError(ctx, oauth2_provider.AccessTokenError{
				ErrorCode:        oauth2_provider.AccessTokenErrorCodeInvalidRequest,
				ErrorDescription: "too many pending device authorizations for this client",
			})
			return
		}
		handleDeviceAccessTokenServerError(ctx, "CreateOAuth2DeviceAuthorization", err)
		return
	}

	verificationURI := httplib.GuessCurrentAppURL(ctx) + "login/oauth/device"
	formattedUserCode := deviceAuthorization.FormattedUserCode()

	ctx.JSON(http.StatusOK, oauth2_provider.DeviceAuthorizationResponse{
		DeviceCode:              deviceCode,
		UserCode:                formattedUserCode,
		VerificationURI:         verificationURI,
		VerificationURIComplete: verificationURI + "?user_code=" + url.QueryEscape(formattedUserCode),
		ExpiresIn:               max(int64(deviceAuthorization.ExpiresAtUnix-timeutil.TimeStampNow()), 0),
		Interval:                deviceAuthorization.PollIntervalSeconds,
	})
}

// DeviceVerifyShowOAuth renders the device code entry page, pre-filled by verification_uri_complete.
// Codes are only looked up on POST, which is CSRF protected and counts failed attempts.
func DeviceVerifyShowOAuth(ctx *context.Context) {
	form := web.GetForm[*forms.DeviceVerificationForm](ctx)
	ctx.Data["Title"] = ctx.Tr("auth.device_code_entry_title")
	ctx.Data["UserCode"] = form.UserCode
	ctx.HTML(http.StatusOK, tplDeviceAuthorization)
}

// loadDeviceAuthorizationByUserCode returns nil after answering with a JSON error for the "form-fetch-action" forms
func loadDeviceAuthorizationByUserCode(ctx *context.Context, userCode string) (*auth_model.OAuth2DeviceAuthorization, *auth_model.OAuth2Application) {
	if ctx.DoerNeedTwoFactorAuth() {
		ctx.JSONError(ctx.Tr("auth.device_two_factor_required"))
		return nil, nil
	}

	if deviceUserCodeFailures(ctx.Doer.ID) >= DeviceUserCodeMaxFailures {
		ctx.JSON(http.StatusTooManyRequests, map[string]any{
			"errorMessage": ctx.Locale.TrString("auth.device_code_too_many_attempts"),
			"renderFormat": "text",
		})
		return nil, nil
	}

	deviceAuthorization, err := auth_model.GetOAuth2DeviceAuthorizationByUserCode(ctx, userCode)
	if err != nil && !errors.Is(err, util.ErrNotExist) {
		ctx.JSONErrorAuto(err)
		return nil, nil
	}
	if err != nil || deviceAuthorization.IsExpired() {
		recordDeviceUserCodeFailure(ctx.Doer.ID)
		ctx.JSONError(ctx.Tr("auth.device_code_invalid"))
		return nil, nil
	}
	if deviceAuthorization.Status == auth_model.OAuth2DeviceAuthorizationDenied {
		ctx.JSONError(ctx.Tr("auth.device_code_denied"))
		return nil, nil
	}

	app, err := auth_model.GetOAuth2ApplicationByID(ctx, deviceAuthorization.ApplicationID)
	if err != nil {
		ctx.JSONErrorAuto(err)
		return nil, nil
	}
	// the owner may have turned the device flow off after the code was issued
	if !app.EnableDeviceFlow || app.ConfidentialClient {
		ctx.JSONError(ctx.Tr("auth.device_code_invalid"))
		return nil, nil
	}
	return deviceAuthorization, app
}

// DeviceVerifyOAuth answers the entered device code with the consent panel, which replaces the entry form
func DeviceVerifyOAuth(ctx *context.Context) {
	form := web.GetForm[*forms.DeviceVerificationForm](ctx)
	deviceAuthorization, app := loadDeviceAuthorizationByUserCode(ctx, form.UserCode)
	if deviceAuthorization == nil {
		return
	}
	if deviceAuthorization.Status != auth_model.OAuth2DeviceAuthorizationPending {
		renderOAuthDeviceAuthorizationComplete(ctx, true)
		return
	}

	// SkipSecondaryAuthorization is deliberately not honoured here: the device requesting
	// the code may not be the user's, so RFC 8628 §5.4 wants the app and scopes on screen
	if err := setOAuthDeviceAuthorizationData(ctx, app, deviceAuthorization); err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	ctx.HTML(http.StatusOK, tplDeviceAuthorizationPanel)
}

// DeviceGrantApplicationOAuth stores the consent decision and answers with the result panel
func DeviceGrantApplicationOAuth(ctx *context.Context) {
	form := web.GetForm[*forms.DeviceGrantApplicationForm](ctx)
	deviceAuthorization, app := loadDeviceAuthorizationByUserCode(ctx, form.UserCode)
	if deviceAuthorization == nil {
		return
	}
	if deviceAuthorization.Status != auth_model.OAuth2DeviceAuthorizationPending {
		renderOAuthDeviceAuthorizationComplete(ctx, true)
		return
	}

	var changed bool
	var err error
	if form.Granted {
		// the device gets a grant of its own when it collects its token, so other sign-ins of this app are not touched
		changed, err = deviceAuthorization.MarkApproved(ctx, ctx.Doer.ID)
	} else {
		changed, err = deviceAuthorization.MarkDenied(ctx, ctx.Doer.ID)
	}
	if err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	if !changed { // decided concurrently in another tab
		ctx.JSONError(ctx.Tr("auth.device_code_invalid"))
		return
	}
	if form.Granted {
		audit.Record(ctx, audit_model.UserOAuth2ApplicationGrant, ctx.Doer, "oauth2_application", app.Name, "granted_scope", deviceAuthorization.Scope)
	}
	renderOAuthDeviceAuthorizationComplete(ctx, form.Granted)
}

func handleDeviceCode(ctx *context.Context, form forms.AccessTokenForm, serverKey, clientKey oauth2_provider.JWTSigningKey) {
	app := loadPublicOAuth2App(ctx, form.ClientID)
	if app == nil {
		return
	}

	deviceAuthorization, err := auth_model.GetOAuth2DeviceAuthorizationByDeviceCode(ctx, form.DeviceCode)
	if errors.Is(err, util.ErrNotExist) {
		handleAccessTokenError(ctx, oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeInvalidGrant,
			ErrorDescription: "device code is invalid",
		})
		return
	} else if err != nil {
		handleDeviceAccessTokenServerError(ctx, "GetOAuth2DeviceAuthorizationByDeviceCode", err)
		return
	}
	if deviceAuthorization.ApplicationID != app.ID {
		handleAccessTokenError(ctx, oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeInvalidGrant,
			ErrorDescription: "device code is invalid",
		})
		return
	}
	if deviceAuthorization.IsExpired() {
		handleAccessTokenError(ctx, oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeExpiredToken,
			ErrorDescription: "device code expired",
		})
		return
	}

	switch deviceAuthorization.Status {
	case auth_model.OAuth2DeviceAuthorizationPending:
		slowDown, err := deviceAuthorization.RegisterPoll(ctx)
		if err != nil {
			handleDeviceAccessTokenServerError(ctx, "RegisterPoll", err)
			return
		}
		if slowDown {
			handleAccessTokenError(ctx, oauth2_provider.AccessTokenError{
				ErrorCode:        oauth2_provider.AccessTokenErrorCodeSlowDown,
				ErrorDescription: "polling too quickly",
			})
			return
		}
		handleAccessTokenError(ctx, oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeAuthorizationPending,
			ErrorDescription: "device authorization pending",
		})
		return
	case auth_model.OAuth2DeviceAuthorizationDenied:
		handleAccessTokenError(ctx, oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeAccessDenied,
			ErrorDescription: "device authorization denied",
		})
		return
	case auth_model.OAuth2DeviceAuthorizationConsumed:
		handleAccessTokenError(ctx, oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeInvalidGrant,
			ErrorDescription: "device code already used",
		})
		return
	}

	resp, err := db.WithTx2(ctx, func(ctx stdctx.Context) (*oauth2_provider.AccessTokenResponse, error) {
		grant, err := deviceAuthorization.Consume(ctx)
		if err != nil {
			return nil, err
		}
		if grant == nil {
			return nil, determineOAuthDeviceAuthConsumeFailureError(ctx, deviceAuthorization.ID)
		}
		// a nil *AccessTokenError must not be returned as "error": it would be a non-nil interface
		resp, tokenErr := oauth2_provider.NewAccessTokenResponse(ctx, grant, serverKey, clientKey)
		if tokenErr != nil {
			return nil, *tokenErr
		}
		return resp, nil
	})
	if err != nil {
		var accessTokenErr oauth2_provider.AccessTokenError
		switch {
		case errors.As(err, &accessTokenErr):
			handleAccessTokenError(ctx, accessTokenErr)
		default:
			handleDeviceAccessTokenServerError(ctx, "consumeDeviceAuthorization", err)
		}
		return
	}
	ctx.JSON(http.StatusOK, resp)
}

// handleDeviceAccessTokenServerError keeps the token endpoint on JSON, since polling clients cannot parse an HTML error page.
func handleDeviceAccessTokenServerError(ctx *context.Context, name string, err error) {
	log.Error("%s: %v", name, err)
	ctx.JSON(http.StatusInternalServerError, oauth2_provider.AccessTokenError{
		ErrorCode:        oauth2_provider.AccessTokenErrorCodeServerError,
		ErrorDescription: "an internal error occurred",
	})
}

func renderOAuthDeviceAuthorizationComplete(ctx *context.Context, granted bool) {
	ctx.Data["DeviceAuthorizationDone"] = true
	ctx.Data["Granted"] = granted
	ctx.HTML(http.StatusOK, tplDeviceAuthorizationPanel)
}

func determineOAuthDeviceAuthConsumeFailureError(ctx stdctx.Context, deviceAuthorizationID int64) error {
	deviceAuthorization, err := auth_model.GetOAuth2DeviceAuthorizationByID(ctx, deviceAuthorizationID)
	if err != nil && !errors.Is(err, util.ErrNotExist) {
		return err
	}
	if err != nil {
		return oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeInvalidGrant,
			ErrorDescription: "device code is invalid",
		}
	}
	if deviceAuthorization.IsExpired() {
		return oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeExpiredToken,
			ErrorDescription: "device code expired",
		}
	}

	switch deviceAuthorization.Status {
	case auth_model.OAuth2DeviceAuthorizationPending:
		return oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeAuthorizationPending,
			ErrorDescription: "device authorization pending",
		}
	case auth_model.OAuth2DeviceAuthorizationDenied:
		return oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeAccessDenied,
			ErrorDescription: "device authorization denied",
		}
	case auth_model.OAuth2DeviceAuthorizationConsumed:
		return oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeInvalidGrant,
			ErrorDescription: "device code already used",
		}
	default:
		return oauth2_provider.AccessTokenError{
			ErrorCode:        oauth2_provider.AccessTokenErrorCodeInvalidGrant,
			ErrorDescription: "device code is invalid",
		}
	}
}

func setOAuthDeviceAuthorizationData(ctx *context.Context, app *auth_model.OAuth2Application, deviceAuthorization *auth_model.OAuth2DeviceAuthorization) error {
	ctx.Data["Application"] = app
	ctx.Data["DeviceAuthorization"] = deviceAuthorization
	ctx.Data["AdditionalScopes"] = oauth2_provider.GrantAdditionalScopes(deviceAuthorization.Scope) != auth_model.AccessTokenScopeAll
	ctx.Data["Scope"] = deviceAuthorization.Scope
	var user *user_model.User
	if app.UID != 0 {
		var err error
		user, err = user_model.GetUserByID(ctx, app.UID)
		if err != nil {
			return err
		}
	}
	ctx.Data["ApplicationCreatorLinkHTML"] = oauthApplicationCreatorLinkHTML(user)
	return nil
}
