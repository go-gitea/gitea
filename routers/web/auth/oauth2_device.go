// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	stdctx "context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	audit_model "gitea.dev/models/audit"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/httplib"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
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

var (
	errDeviceCodeInvalid = tokenError(oauth2_provider.AccessTokenErrorCodeInvalidGrant, "device code is invalid")
	errDeviceCodeExpired = tokenError(oauth2_provider.AccessTokenErrorCodeExpiredToken, "device code expired")
	errDeviceCodePending = tokenError(oauth2_provider.AccessTokenErrorCodeAuthorizationPending, "device authorization pending")
	errDeviceCodeDenied  = tokenError(oauth2_provider.AccessTokenErrorCodeAccessDenied, "device authorization denied")
)

func tokenError(code oauth2_provider.AccessTokenErrorCode, description string) oauth2_provider.AccessTokenError {
	return oauth2_provider.AccessTokenError{ErrorCode: code, ErrorDescription: description}
}

func loadPublicOAuth2App(ctx *context.Context, clientID string) *auth_model.OAuth2Application {
	app, err := auth_model.GetOAuth2ApplicationByClientID(ctx, clientID)
	if err != nil {
		handleAccessTokenError(ctx, tokenError(oauth2_provider.AccessTokenErrorCodeInvalidClient, fmt.Sprintf("cannot load client with client id: %q", clientID)))
		return nil
	}
	if app.ConfidentialClient {
		handleAccessTokenError(ctx, tokenError(oauth2_provider.AccessTokenErrorCodeUnauthorizedClient, "device authorization is only supported for public clients"))
		return nil
	}
	if !app.EnableDeviceFlow {
		handleAccessTokenError(ctx, tokenError(oauth2_provider.AccessTokenErrorCodeUnauthorizedClient, "device authorization is not enabled for this client"))
		return nil
	}
	return app
}

func DeviceAuthorizationOAuth(ctx *context.Context) {
	if ctx.HasError() {
		handleAccessTokenError(ctx, tokenError(oauth2_provider.AccessTokenErrorCodeInvalidRequest, "client_id is required and scope must be a string"))
		return
	}
	form := web.GetForm[*forms.DeviceAuthorizationForm](ctx)
	app := loadPublicOAuth2App(ctx, form.ClientID)
	if app == nil {
		return
	}

	deviceAuthorization, deviceCode, err := auth_model.CreateOAuth2DeviceAuthorization(ctx, app, oauth2_provider.NormalizeGrantScope(form.Scope), httplib.RemoteHost(ctx.Req))
	if err != nil {
		if errors.Is(err, auth_model.ErrOAuth2DeviceAuthorizationLimitReached) {
			handleAccessTokenError(ctx, tokenError(oauth2_provider.AccessTokenErrorCodeInvalidRequest, "too many pending device authorizations for this client"))
		} else {
			handleDeviceAccessTokenServerError(ctx, "CreateOAuth2DeviceAuthorization", err)
		}
		return
	}

	verificationURI := httplib.GuessCurrentAppURL(ctx) + "login/oauth/device"
	userCode := deviceAuthorization.FormattedUserCode()
	ctx.JSON(http.StatusOK, oauth2_provider.DeviceAuthorizationResponse{
		DeviceCode:              deviceCode,
		UserCode:                userCode,
		VerificationURI:         verificationURI,
		VerificationURIComplete: verificationURI + "?user_code=" + userCode,
		ExpiresIn:               setting.OAuth2.DeviceFlowExpirationTime,
		Interval:                deviceAuthorization.PollIntervalSeconds,
	})
}

// DeviceVerifyShowOAuth only prefills the code, it is looked up on POST, which counts failed attempts
func DeviceVerifyShowOAuth(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("auth.device_code_entry_title")
	ctx.Data["UserCode"] = ctx.FormString("user_code")
	ctx.HTML(http.StatusOK, tplDeviceAuthorization)
}

func loadDeviceAuthorizationByUserCode(ctx *context.Context, userCode string) (*auth_model.OAuth2DeviceAuthorization, *auth_model.OAuth2Application) {
	if ctx.DoerNeedTwoFactorAuth() {
		ctx.JSONError(ctx.Tr("auth.device_two_factor_required"))
		return nil, nil
	}

	failuresKey := "oauth2_device_user_code_failures:" + strconv.FormatInt(ctx.Doer.ID, 10)
	cachedFailures, _ := ctx.Cache.Get(failuresKey)
	failures, _ := strconv.Atoi(cachedFailures)
	if failures >= 10 { // RFC 8628 section 5.1 asks for a limit on user code guesses
		ctx.JSONError(ctx.Tr("auth.device_code_too_many_attempts"))
		return nil, nil
	}

	deviceAuthorization, err := auth_model.GetOAuth2DeviceAuthorizationByUserCode(ctx, userCode)
	if err != nil && !errors.Is(err, util.ErrNotExist) {
		ctx.JSONErrorAuto(err)
		return nil, nil
	}
	if err != nil || deviceAuthorization.IsExpired() {
		// a successful entry does not reset the count, anyone can request valid codes to interleave
		if err := ctx.Cache.Put(failuresKey, strconv.Itoa(failures+1), 15*60); err != nil {
			log.Error("loadDeviceAuthorizationByUserCode: %v", err)
		}
		ctx.JSONError(ctx.Tr("auth.device_code_invalid"))
		return nil, nil
	}
	if deviceAuthorization.Status != auth_model.OAuth2DeviceAuthorizationPending {
		ctx.JSONError(ctx.Tr("auth.device_code_decided"))
		return nil, nil
	}

	app, err := auth_model.GetOAuth2ApplicationByID(ctx, deviceAuthorization.ApplicationID)
	if err != nil {
		ctx.JSONErrorAuto(err)
		return nil, nil
	}
	if !app.EnableDeviceFlow || app.ConfidentialClient {
		ctx.JSONError(ctx.Tr("auth.device_code_invalid"))
		return nil, nil
	}
	return deviceAuthorization, app
}

// DeviceVerifyOAuth ignores SkipSecondaryAuthorization, the requesting device may not be the user's (RFC 8628 section 5.4)
func DeviceVerifyOAuth(ctx *context.Context) {
	form := context.GetFetchActionForm[*forms.DeviceVerificationForm](ctx)
	if form == nil {
		return
	}
	deviceAuthorization, app := loadDeviceAuthorizationByUserCode(ctx, form.UserCode)
	if deviceAuthorization == nil {
		return
	}

	var owner *user_model.User
	if app.UID != 0 {
		var err error
		if owner, err = user_model.GetUserByID(ctx, app.UID); err != nil {
			ctx.JSONErrorAuto(err)
			return
		}
	}
	ctx.Data["Application"] = app
	ctx.Data["DeviceAuthorization"] = deviceAuthorization
	ctx.Data["AdditionalScopes"] = oauth2_provider.GrantAdditionalScopes(deviceAuthorization.Scope) != auth_model.AccessTokenScopeAll
	ctx.Data["ApplicationCreatorLinkHTML"] = oauthApplicationCreatorLinkHTML(owner)
	ctx.HTML(http.StatusOK, tplDeviceAuthorizationPanel)
}

func DeviceGrantApplicationOAuth(ctx *context.Context) {
	form := context.GetFetchActionForm[*forms.DeviceVerificationForm](ctx)
	if form == nil {
		return
	}
	deviceAuthorization, app := loadDeviceAuthorizationByUserCode(ctx, form.UserCode)
	if deviceAuthorization == nil {
		return
	}

	var changed bool
	var err error
	if form.Granted {
		changed, err = deviceAuthorization.MarkApproved(ctx, ctx.Doer.ID)
	} else {
		changed, err = deviceAuthorization.MarkDenied(ctx, ctx.Doer.ID)
	}
	if err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	if !changed { // decided concurrently in another tab
		ctx.JSONError(ctx.Tr("auth.device_code_decided"))
		return
	}
	if form.Granted {
		audit.Record(ctx, audit_model.UserOAuth2ApplicationGrant, ctx.Doer, "oauth2_application", app.Name, "granted_scope", deviceAuthorization.Scope)
	}
	ctx.Data["DeviceAuthorizationDone"] = true
	ctx.Data["Granted"] = form.Granted
	ctx.HTML(http.StatusOK, tplDeviceAuthorizationPanel)
}

func handleDeviceCode(ctx *context.Context, form forms.AccessTokenForm, serverKey, clientKey oauth2_provider.JWTSigningKey) {
	app := loadPublicOAuth2App(ctx, form.ClientID)
	if app == nil {
		return
	}

	deviceAuthorization, err := auth_model.GetOAuth2DeviceAuthorizationByDeviceCode(ctx, form.DeviceCode)
	if err != nil && !errors.Is(err, util.ErrNotExist) {
		handleDeviceAccessTokenServerError(ctx, "GetOAuth2DeviceAuthorizationByDeviceCode", err)
		return
	}
	if err != nil || deviceAuthorization.ApplicationID != app.ID {
		handleAccessTokenError(ctx, errDeviceCodeInvalid)
		return
	}
	if deviceAuthorization.IsExpired() {
		handleAccessTokenError(ctx, errDeviceCodeExpired)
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
			handleAccessTokenError(ctx, tokenError(oauth2_provider.AccessTokenErrorCodeSlowDown, "polling too quickly"))
			return
		}
		handleAccessTokenError(ctx, errDeviceCodePending)
		return
	case auth_model.OAuth2DeviceAuthorizationDenied:
		handleAccessTokenError(ctx, errDeviceCodeDenied)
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
			handleDeviceAccessTokenServerError(ctx, "Consume", err)
		}
		return
	}
	ctx.JSON(http.StatusOK, resp)
}

// handleDeviceAccessTokenServerError answers in JSON, polling clients cannot parse the HTML error page
func handleDeviceAccessTokenServerError(ctx *context.Context, name string, err error) {
	log.Error("%s: %v", name, err)
	ctx.JSON(http.StatusInternalServerError, tokenError(oauth2_provider.AccessTokenErrorCodeServerError, "an internal error occurred"))
}

func determineOAuthDeviceAuthConsumeFailureError(ctx stdctx.Context, deviceAuthorizationID int64) error {
	deviceAuthorization, err := auth_model.GetOAuth2DeviceAuthorizationByID(ctx, deviceAuthorizationID)
	if err != nil && !errors.Is(err, util.ErrNotExist) {
		return err
	}
	if err != nil {
		return errDeviceCodeInvalid
	}
	if deviceAuthorization.IsExpired() {
		return errDeviceCodeExpired
	}

	switch deviceAuthorization.Status {
	case auth_model.OAuth2DeviceAuthorizationPending:
		return errDeviceCodePending
	case auth_model.OAuth2DeviceAuthorizationDenied:
		return errDeviceCodeDenied
	default:
		return errDeviceCodeInvalid
	}
}
