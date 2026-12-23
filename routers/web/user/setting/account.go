// Copyright 2014 The Gogs Authors. All rights reserved.
// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"errors"
	"net/http"
	"time"

	audit_model "gitea.dev/models/audit"
	org_model "gitea.dev/models/organization"
	packages_model "gitea.dev/models/packages"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/auth/password"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/services/audit"
	"gitea.dev/services/auth"
	"gitea.dev/services/auth/source/db"
	"gitea.dev/services/auth/source/oauth2"
	"gitea.dev/services/auth/source/smtp"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
	"gitea.dev/services/mailer"
	"gitea.dev/services/user"
)

const (
	tplSettingsAccount templates.TplName = "user/settings/account"
)

// Account renders change user's password, user's email and user suicide page
func Account(ctx *context.Context) {
	if user_model.IsFeatureDisabledWithLoginType(ctx.Doer, setting.UserFeatureManageCredentials, setting.UserFeatureDeletion) {
		ctx.NotFound()
		return
	}

	ctx.Data["PageIsSettingsAccount"] = true
	ctx.Data["Email"] = ctx.Doer.Email

	renderAccount(ctx)
}

// AccountPost response for change user's password
func AccountPost(ctx *context.Context) {
	if user_model.IsFeatureDisabledWithLoginType(ctx.Doer, setting.UserFeatureManageCredentials) {
		ctx.NotFound()
		return
	}

	form := web.GetForm[*forms.ChangePasswordForm](ctx)
	ctx.Data["PageIsSettingsAccount"] = true
	ctx.Data["Email"] = ctx.Doer.Email

	if ctx.HasError() {
		renderAccount(ctx)
		return
	}

	if ctx.Doer.IsPasswordSet() && !ctx.Doer.ValidatePassword(form.OldPassword) {
		ctx.Flash.Error(ctx.Tr("settings.password_incorrect"))
	} else if form.Password != form.Retype {
		ctx.Flash.Error(ctx.Tr("form.password_not_match"))
	} else {
		opts := &user.UpdateAuthOptions{
			Password:           optional.Some(form.Password),
			MustChangePassword: optional.Some(false),
		}
		if err := user.UpdateAuth(ctx, ctx.Doer, opts); err != nil {
			switch {
			case errors.Is(err, password.ErrMinLength):
				ctx.Flash.Error(ctx.Tr("auth.password_too_short", setting.MinPasswordLength))
			case errors.Is(err, password.ErrComplexity):
				ctx.Flash.Error(password.BuildComplexityError(ctx.Locale))
			case errors.Is(err, password.ErrIsPwned):
				ctx.Flash.Error(ctx.Tr("auth.password_pwned", "https://haveibeenpwned.com/Passwords"))
			case password.IsErrIsPwnedRequest(err):
				ctx.Flash.Error(ctx.Tr("auth.password_pwned_err"))
			default:
				ctx.ServerErrorAuto(err)
				return
			}
		} else {
			ctx.Flash.Success(ctx.Tr("settings.change_password_success"))
		}
	}

	ctx.Redirect(setting.AppSubURL + "/user/settings/account")
}

// EmailPost response for change user's email
func EmailPost(ctx *context.Context) {
	if user_model.IsFeatureDisabledWithLoginType(ctx.Doer, setting.UserFeatureManageCredentials) {
		ctx.NotFound()
		return
	}

	// Make email address primary.
	if ctx.FormString("_method") == "PRIMARY" {
		emailID := ctx.FormInt64("id")
		if err := user_model.MakeActiveEmailPrimary(ctx, ctx.Doer.ID, emailID); err != nil {
			if user_model.IsErrEmailAddressNotExist(err) {
				ctx.Flash.Error(ctx.Tr("settings.email_primary_not_found"))
				ctx.JSONRedirect(setting.AppSubURL + "/user/settings/account")
				return
			}
			ctx.ServerErrorAuto(err)
			return
		}

		if email, err := user_model.GetEmailAddressByID(ctx, ctx.Doer.ID, emailID); err != nil {
			log.Error("GetEmailAddressByID: %v", err)
		} else if email != nil {
			audit.Record(ctx, audit_model.UserEmailPrimaryChange, ctx.Doer, "email", email.Email)
		}
		log.Trace("Email made primary: %s", ctx.Doer.Name)
		ctx.JSONRedirect(setting.AppSubURL + "/user/settings/account")
		return
	}
	// Send activation Email
	if ctx.FormString("_method") == "SENDACTIVATION" {
		var address string
		id := ctx.FormInt64("id")
		email, err := user_model.GetEmailAddressByID(ctx, ctx.Doer.ID, id)
		if err != nil {
			log.Error("GetEmailAddressByID(%d,%d) error: %v", ctx.Doer.ID, id, err)
			ctx.JSONRedirect(setting.AppSubURL + "/user/settings/account")
			return
		}
		if email == nil {
			log.Warn("Send activation failed: EmailAddress[%d] not found for user: %-v", id, ctx.Doer)
			ctx.JSONRedirect(setting.AppSubURL + "/user/settings/account")
			return
		}
		if email.IsActivated {
			log.Debug("Send activation failed: email %s is already activated for user: %-v", email.Email, ctx.Doer)
			ctx.JSONRedirect(setting.AppSubURL + "/user/settings/account")
			return
		}
		if email.IsPrimary && ctx.Doer.IsActive && !setting.Service.RegisterEmailConfirm {
			log.Debug("Send activation failed: email %s is already activated for user: %-v", email.Email, ctx.Doer)
			ctx.JSONRedirect(setting.AppSubURL + "/user/settings/account")
			return
		}
		result, err := user.AcquireVerificationMail(ctx, ctx.Doer)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		switch result {
		case user.VerificationMailCooldown:
			log.Debug("Send activation failed: activation still pending for user: %-v", ctx.Doer)
			ctx.JSONRedirect(setting.AppSubURL + "/user/settings/account")
			return
		case user.VerificationMailDailyLimitReached:
			ctx.JSONError(ctx.Tr("auth.verification_mail_daily_limit"))
			return
		}
		if email.IsPrimary {
			// Only fired when the primary email is inactive (Wrong state)
			mailer.SendActivateAccountMail(ctx.Locale, ctx.Doer)
		} else {
			mailer.SendActivateEmailMail(ctx.Doer, email.Email)
		}
		address = email.Email

		ctx.Flash.Info(ctx.Tr("settings.add_email_confirmation_sent", address, timeutil.MinutesToFriendly(setting.Service.ActiveCodeLives, ctx.Locale)))
		ctx.JSONRedirect(setting.AppSubURL + "/user/settings/account")
		return
	}

	form := context.GetFetchActionForm[*forms.AddEmailForm](ctx)
	if ctx.Written() {
		return
	}

	needConfirm := setting.Service.RegisterEmailConfirm
	if needConfirm {
		result, err := user.AcquireVerificationMail(ctx, ctx.Doer)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		switch result {
		case user.VerificationMailCooldown:
			ctx.JSONErrorWithField(ctx.Tr("settings.can_not_add_email_activations_pending"), "Email")
			return
		case user.VerificationMailDailyLimitReached:
			ctx.JSONErrorWithField(ctx.Tr("auth.verification_mail_daily_limit"), "Email")
			return
		}
	}

	if err := user.AddEmailAddresses(ctx, ctx.Doer, []string{form.Email}); err != nil {
		if needConfirm {
			// no mail was sent, let the user correct the address
			if err := user.ReleaseVerificationMail(ctx, ctx.Doer); err != nil {
				log.Error("ReleaseVerificationMail: %v", err)
			}
		}
		if user_model.IsErrEmailAlreadyUsed(err) {
			ctx.JSONErrorWithField(ctx.Tr("form.email_been_used"), "Email")
		} else if errors.Is(err, util.ErrInvalidArgument) {
			ctx.JSONErrorWithField(ctx.Tr("form.email_invalid"), "Email")
		} else {
			ctx.ServerErrorAuto(err)
		}
		return
	}

	// Send confirmation email
	if needConfirm {
		mailer.SendActivateEmailMail(ctx.Doer, form.Email)
		ctx.Flash.Info(ctx.Tr("settings.add_email_confirmation_sent", form.Email, timeutil.MinutesToFriendly(setting.Service.ActiveCodeLives, ctx.Locale)))
	} else {
		ctx.Flash.Success(ctx.Tr("settings.add_email_success"))
	}

	log.Trace("Email address added: %s", form.Email)
	ctx.JSONRedirect(setting.AppSubURL + "/user/settings/account")
}

// DeleteEmail response for delete user's email
func DeleteEmail(ctx *context.Context) {
	if user_model.IsFeatureDisabledWithLoginType(ctx.Doer, setting.UserFeatureManageCredentials) {
		ctx.NotFound()
		return
	}
	email, err := user_model.GetEmailAddressByID(ctx, ctx.Doer.ID, ctx.FormInt64("id"))
	if err != nil || email == nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if err := user.DeleteEmailAddresses(ctx, ctx.Doer, []string{email.Email}); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	log.Trace("Email address deleted: %s", ctx.Doer.Name)

	ctx.Flash.Success(ctx.Tr("settings.email_deletion_success"))
	ctx.JSONRedirect(setting.AppSubURL + "/user/settings/account")
}

// DeleteAccount render user suicide page and response for delete user himself
func DeleteAccount(ctx *context.Context) {
	if user_model.IsFeatureDisabledWithLoginType(ctx.Doer, setting.UserFeatureDeletion) {
		ctx.HTTPError(http.StatusNotFound)
		return
	}

	if _, _, err := auth.UserSignIn(ctx, ctx.Doer.Name, ctx.FormString("password")); err != nil {
		switch {
		case user_model.IsErrUserNotExist(err):
			ctx.JSONError(ctx.Tr("form.user_not_exist"))
		case errors.Is(err, smtp.ErrUnsupportedLoginType), errors.Is(err, oauth2.ErrAuthSourceNotActivated):
			ctx.JSONError(ctx.Tr("form.unsupported_login_type"))
		case errors.As(err, &db.ErrUserPasswordNotSet{}):
			ctx.JSONError(ctx.Tr("form.unset_password"))
		case errors.As(err, &db.ErrUserPasswordInvalid{}):
			ctx.JSONError(ctx.Tr("form.enterred_invalid_password"))
		default:
			ctx.ServerErrorAuto(err)
		}
		return
	}

	// admin should not delete themself
	if ctx.Doer.IsAdmin {
		ctx.JSONError(ctx.Tr("form.admin_cannot_delete_self"))
		return
	}

	if err := user.DeleteUser(ctx, ctx.Doer, false); err != nil {
		switch {
		case repo_model.IsErrUserOwnRepos(err):
			ctx.JSONError(ctx.Tr("form.still_own_repo"))
		case org_model.IsErrUserHasOrgs(err):
			ctx.JSONError(ctx.Tr("form.still_has_org"))
		case packages_model.IsErrUserOwnPackages(err):
			ctx.JSONError(ctx.Tr("form.still_own_packages"))
		case user_model.IsErrDeleteLastAdminUser(err):
			ctx.JSONError(ctx.Tr("auth.last_admin"))
		default:
			ctx.ServerErrorAuto(err)
		}
		return
	}

	ctx.JSONRedirect(setting.AppSubURL + "/")
}

func renderAccount(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("settings.account")
	emlist, err := user_model.GetEmailAddresses(ctx, ctx.Doer.ID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	type UserEmail struct {
		user_model.EmailAddress
		CanBePrimary bool
	}
	pendingActivation := user.IsVerificationMailCooldownActive(ctx.Doer)
	emails := make([]*UserEmail, len(emlist))
	for i, em := range emlist {
		var email UserEmail
		email.EmailAddress = *em
		email.CanBePrimary = em.IsActivated
		emails[i] = &email
	}
	ctx.Data["Emails"] = emails
	ctx.Data["ActivationsPending"] = pendingActivation
	ctx.Data["CanAddEmails"] = !pendingActivation || !setting.Service.RegisterEmailConfirm

	if setting.Service.UserDeleteWithCommentsMaxTime != 0 {
		ctx.Data["UserDeleteWithCommentsMaxTime"] = setting.Service.UserDeleteWithCommentsMaxTime.String()
		ctx.Data["UserDeleteWithComments"] = ctx.Doer.CreatedUnix.AsTime().Add(setting.Service.UserDeleteWithCommentsMaxTime).After(time.Now())
	}
	ctx.HTML(http.StatusOK, tplSettingsAccount)
}
