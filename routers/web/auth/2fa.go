// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"errors"
	"net/http"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/auth"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	"gitea.dev/modules/session"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
	auth_service "gitea.dev/services/auth"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
)

var (
	tplTwofa        templates.TplName = "user/auth/twofa"
	tplTwofaScratch templates.TplName = "user/auth/twofa_scratch"
)

// TwoFactor shows the user a two-factor authentication page.
func TwoFactor(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("twofa")

	if performAutoLogin(ctx) {
		return
	}

	// Ensure user is in a 2FA session.
	if ctx.Session.Get("twofaUid") == nil {
		ctx.ServerErrorAuto(errors.New("not in 2FA session"))
		return
	}

	ctx.HTML(http.StatusOK, tplTwofa)
}

// TwoFactorPost validates a user's two-factor authentication token.
func TwoFactorPost(ctx *context.Context) {
	form := context.GetFetchActionForm[*forms.TwoFactorAuthForm](ctx)
	if ctx.Written() {
		return
	}

	// Ensure user is in a 2FA session.
	id, hasSession := ctx.Session.Get("twofaUid").(int64)
	if !hasSession {
		ctx.ServerErrorAuto(errors.New("not in 2FA session"))
		return
	}

	if rejectExpiredPendingOAuth2(ctx) {
		return
	}

	twofa, err := auth.GetTwoFactorByUID(ctx, id)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	// Validate the passcode and atomically consume it to prevent reuse/replay.
	tfaResult, err := twofa.ValidateAndConsumeTOTP(ctx, form.Passcode)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if tfaResult == auth.TwoFactorResultValid {
		remember := ctx.Session.Get("twofaRemember").(bool) //nolint:forcetypeassert // must exist
		u, err := user_model.GetUserByID(ctx, id)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}

		if finishTwoFactorSignIn(ctx, u, remember) {
			redirectAfterAuth(ctx)
		}
		return
	}

	if u, err := user_model.GetUserByID(ctx, id); err == nil {
		audit.RecordAs(ctx, u, audit_model.UserAuthenticationFailTwoFactor, u)
		log.Warn("Failed authentication attempt for %s from %s: invalid two-factor passcode", u.Name, ctx.RemoteAddr())
	}
	errMsg := ctx.Tr(util.Iif(tfaResult == auth.TwoFactorResultTooManyAttempts, "auth.twofa_too_many_attempts", "auth.twofa_passcode_incorrect"))
	ctx.JSONError(errMsg)
}

// TwoFactorScratch shows the scratch code form for two-factor authentication.
func TwoFactorScratch(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("twofa_scratch")

	if performAutoLogin(ctx) {
		return
	}

	// Ensure user is in a 2FA session.
	if ctx.Session.Get("twofaUid") == nil {
		ctx.ServerErrorAuto(errors.New("not in 2FA session"))
		return
	}

	ctx.HTML(http.StatusOK, tplTwofaScratch)
}

// TwoFactorScratchPost validates and invalidates a user's two-factor scratch token.
func TwoFactorScratchPost(ctx *context.Context) {
	form := context.GetFetchActionForm[*forms.TwoFactorScratchAuthForm](ctx)
	if ctx.Written() {
		return
	}

	// Ensure user is in a 2FA session.
	id, hasSession := ctx.Session.Get("twofaUid").(int64)
	if !hasSession {
		ctx.ServerErrorAuto(errors.New("not in 2FA session"))
		return
	}

	if rejectExpiredPendingOAuth2(ctx) {
		return
	}

	twofa, err := auth.GetTwoFactorByUID(ctx, id)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	// Validate the passcode with the stored TOTP secret.
	if twofa.VerifyScratchToken(form.Token) {
		// Invalidate the scratch token.
		token, err := twofa.GenerateScratchToken()
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		if err = auth.UpdateTwoFactor(ctx, twofa); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}

		remember := ctx.Session.Get("twofaRemember").(bool) //nolint:forcetypeassert // must exist
		u, err := user_model.GetUserByID(ctx, id)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}

		if !finishTwoFactorSignIn(ctx, u, remember) {
			return
		}
		ctx.Flash.Info(ctx.Tr("auth.twofa_scratch_used", token))
		ctx.Redirect(setting.AppSubURL + "/user/settings/security")
		return
	}

	if u, err := user_model.GetUserByID(ctx, id); err == nil {
		audit.RecordAs(ctx, u, audit_model.UserAuthenticationFailTwoFactor, u)
	}
	ctx.JSONError(ctx.Tr("auth.twofa_scratch_token_incorrect"))
}

// must run before the second factor is consumed, a scratch code would be used up without signing in otherwise
func rejectExpiredPendingOAuth2(ctx *context.Context) bool {
	pending, ok := ctx.Session.Get(session.KeyOAuth2PendingSignIn).(pendingOAuth2)
	if !ok || pending.CreatedUnix.AddDuration(pendingOAuth2MaxAge) >= timeutil.TimeStampNow() {
		return false
	}
	auth_service.ClearSessionKeysForSignIn(ctx.Session)
	ctx.Flash.Error(ctx.Tr("auth.oauth.signin.error.expired"))
	ctx.JSONRedirect(setting.AppSubURL + "/user/login")
	return true
}

func finishTwoFactorSignIn(ctx *context.Context, user *user_model.User, remember bool) bool {
	if pending, ok := ctx.Session.Get(session.KeyOAuth2PendingSignIn).(pendingOAuth2); ok {
		if err := pending.apply(ctx, user); err != nil {
			ctx.ServerErrorAuto(err)
			return false
		}
	}
	handleSignInFull(ctx, user, remember)
	return !ctx.Written()
}
