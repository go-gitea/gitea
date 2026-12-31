// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package security

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/auth"
	user_model "gitea.dev/models/user"
	wa "gitea.dev/modules/auth/webauthn"
	"gitea.dev/modules/log"
	"gitea.dev/modules/session"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/services/audit"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// WebAuthnRegister initializes the webauthn registration procedure
func WebAuthnRegister(ctx *context.Context) {
	if user_model.IsFeatureDisabledWithLoginType(ctx.Doer, setting.UserFeatureManageMFA) {
		ctx.HTTPError(http.StatusNotFound)
		return
	}

	form := web.GetForm[*forms.WebauthnRegistrationForm](ctx)
	if form.Name == "" {
		// Set name to the hexadecimal of the current time
		form.Name = strconv.FormatInt(time.Now().UnixNano(), 16)
	}

	cred, err := auth.GetWebAuthnCredentialByName(ctx, ctx.Doer.ID, form.Name)
	if err != nil && !auth.IsErrWebAuthnCredentialNotExist(err) {
		ctx.ServerErrorAuto(err)
		return
	}
	if cred != nil {
		ctx.JSONError(ctx.Locale.TrString("settings.webauthn_nickname_been_used"))
		return
	}

	_ = ctx.Session.Delete("webauthnRegistration")
	if err := ctx.Session.Set("webauthnName", form.Name); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	webAuthnUser := wa.NewWebAuthnUser(ctx, ctx.Doer)
	// the exclusions stop enrolling the same authenticator twice
	credentials, err := auth.GetWebAuthnCredentialsByUID(ctx, ctx.Doer.ID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	exclusions := webauthn.Credentials(credentials.ToCredentials()).CredentialDescriptors()
	credentialOptions, sessionData, err := wa.WebAuthn.BeginRegistration(webAuthnUser, webauthn.WithExclusions(exclusions), webauthn.WithCredentialParameters(webauthn.CredentialParametersPQCRecommendedL3()), webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
		// if discoverable, a finder of a key without PIN could set one and skip the password
		ResidentKey: util.Iif(form.IsPasskey, protocol.ResidentKeyRequirementRequired, protocol.ResidentKeyRequirementDiscouraged),
		// for passkeys, anything else makes Chromium raise it to credProtect level 3, hiding it from the second factor
		UserVerification: util.Iif(form.IsPasskey, protocol.VerificationRequired, protocol.VerificationPreferred),
	}))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	// Save the session data as marshaled JSON
	if err = ctx.Session.Set("webauthnRegistration", sessionData); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.JSON(http.StatusOK, credentialOptions)
}

// WebauthnRegisterPost receives the response of the security key
func WebauthnRegisterPost(ctx *context.Context) {
	if user_model.IsFeatureDisabledWithLoginType(ctx.Doer, setting.UserFeatureManageMFA) {
		ctx.HTTPError(http.StatusNotFound)
		return
	}

	name, ok := ctx.Session.Get("webauthnName").(string)
	if !ok || name == "" {
		ctx.ServerErrorAuto(errors.New("no webauthnName"))
		return
	}

	// Load the session data
	sessionData, ok := ctx.Session.Get("webauthnRegistration").(*webauthn.SessionData)
	if !ok || sessionData == nil {
		ctx.ServerErrorAuto(errors.New("no registration"))
		return
	}
	defer func() {
		_ = ctx.Session.Delete("webauthnRegistration")
	}()

	parsedResponse, err := protocol.ParseCredentialCreationResponse(ctx.Req)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	isPasskey := sessionData.UserVerification == protocol.VerificationRequired
	if isPasskey && !parsedResponse.Response.AttestationObject.AuthData.Flags.HasUserVerified() {
		ctx.JSONError(ctx.Locale.TrString("settings.passkey_unverified")) // Firefox ignores "required" without PIN
		return
	}

	// Verify that the challenge succeeded
	webAuthnUser := wa.NewWebAuthnUser(ctx, ctx.Doer)
	cred, err := wa.WebAuthn.CreateCredential(webAuthnUser, *sessionData, parsedResponse)
	if err != nil {
		if pErr, ok := err.(*protocol.Error); ok {
			log.Error("Unable to finish registration due to error: %v\nDevInfo: %s", pErr, pErr.DevInfo)
		}
		ctx.ServerErrorAuto(err)
		return
	}

	dbCred, err := auth.GetWebAuthnCredentialByName(ctx, ctx.Doer.ID, name)
	if err != nil && !auth.IsErrWebAuthnCredentialNotExist(err) {
		ctx.ServerErrorAuto(err)
		return
	}
	if dbCred != nil {
		ctx.JSONError(ctx.Locale.TrString("settings.webauthn_nickname_been_used"))
		return
	}

	// Create the credential
	dbCred, err = auth.CreateCredential(ctx, ctx.Doer.ID, name, cred, isPasskey)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	_ = ctx.Session.Delete("webauthnName")
	_ = ctx.Session.Set(session.KeyUserHasTwoFactorAuth, true)

	audit.Record(ctx, audit_model.UserWebAuthAdd, ctx.Doer, "credential", dbCred.Name)

	ctx.JSON(http.StatusCreated, cred)
}

// WebauthnRename changes the nickname of a security key
func WebauthnRename(ctx *context.Context) {
	if user_model.IsFeatureDisabledWithLoginType(ctx.Doer, setting.UserFeatureManageMFA) {
		ctx.HTTPError(http.StatusNotFound)
		return
	}

	form := context.GetFetchActionForm[*forms.WebauthnRenameForm](ctx)
	if form == nil {
		return
	}

	cred, err := auth.GetWebAuthnCredentialByID(ctx, ctx.Doer.ID, ctx.FormInt64("id"))
	if err != nil {
		ctx.JSONErrorAuto(err)
		return
	}

	renamed, err := auth.RenameCredential(ctx, ctx.Doer.ID, form.ID, form.Name)
	if err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	if renamed {
		audit.Record(ctx, audit_model.UserWebAuthRename, ctx.Doer, "previous_credential", cred.Name, "credential", form.Name)
	}
	ctx.JSONRedirect(setting.AppSubURL + "/user/settings/security")
}

// WebauthnDelete deletes a security key by id
func WebauthnDelete(ctx *context.Context) {
	if user_model.IsFeatureDisabledWithLoginType(ctx.Doer, setting.UserFeatureManageMFA) {
		ctx.HTTPError(http.StatusNotFound)
		return
	}

	cred, err := auth.GetWebAuthnCredentialByID(ctx, ctx.Doer.ID, ctx.FormInt64("id"))
	if err != nil {
		ctx.JSONErrorAuto(err)
		return
	}

	if ok, err := auth.DeleteCredential(ctx, ctx.Doer.ID, cred.ID); err != nil {
		ctx.ServerErrorAuto(err)
		return
	} else if ok {
		audit.Record(ctx, audit_model.UserWebAuthRemove, ctx.Doer, "credential", cred.Name)
	}
	ctx.JSONRedirect(setting.AppSubURL + "/user/settings/security")
}
