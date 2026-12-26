// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mailer

import (
	"bytes"
	"context"
	"fmt"

	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/translation"
	sender_service "gitea.dev/services/mailer/sender"
)

const (
	mailAuthActivate       templates.TplName = "mail/user/auth/activate"
	mailAuthActivateEmail  templates.TplName = "mail/user/auth/activate_email"
	mailAuthResetPassword  templates.TplName = "mail/user/auth/reset_passwd"
	mailAuthRegisterNotify templates.TplName = "mail/user/auth/register_notify"
	mailAuthAdminNewUser   templates.TplName = "mail/user/auth/admin_new_user"
	mailAuthActivated      templates.TplName = "mail/user/auth/activated"
)

// sendUserMail sends a mail to the user
func sendUserMail(language string, u *user_model.User, tpl templates.TplName, code, subject, info string) {
	locale := translation.NewLocale(language)
	data := map[string]any{
		"locale":            locale,
		"DisplayName":       u.DisplayName(),
		"Username":          u.Name,
		"ActiveCodeLives":   timeutil.MinutesToFriendly(setting.Service.ActiveCodeLives, locale),
		"ResetPwdCodeLives": timeutil.MinutesToFriendly(setting.Service.ResetPwdCodeLives, locale),
		"Code":              code,
		"Language":          locale.Language(),
	}

	subject = renderMailSubject(tpl, data, subject)
	var content bytes.Buffer

	if err := LoadedTemplates().BodyTemplates.ExecuteTemplate(&content, string(tpl), data); err != nil {
		log.Error("Template: %v", err)
		return
	}

	msg := sender_service.NewMessage(u.EmailTo(), subject, content.String())
	msg.Info = fmt.Sprintf("UID: %d, %s", u.ID, info)

	SendAsync(msg)
}

// SendActivateAccountMail sends an activation mail to the user (new user registration)
func SendActivateAccountMail(locale translation.Locale, u *user_model.User) {
	if setting.MailService == nil {
		// No mail service configured
		return
	}
	opts := &user_model.TimeLimitCodeOptions{Purpose: user_model.TimeLimitCodeActivateAccount}
	sendUserMail(locale.Language(), u, mailAuthActivate, user_model.GenerateUserTimeLimitCode(opts, u), locale.TrString("mail.activate_account"), "activate account")
}

// SendResetPasswordMail sends a password reset mail to the user
func SendResetPasswordMail(u *user_model.User) {
	if setting.MailService == nil {
		// No mail service configured
		return
	}
	locale := translation.NewLocale(u.Language)
	opts := &user_model.TimeLimitCodeOptions{Purpose: user_model.TimeLimitCodeResetPassword}
	sendUserMail(u.Language, u, mailAuthResetPassword, user_model.GenerateUserTimeLimitCode(opts, u), locale.TrString("mail.reset_password"), "recover account")
}

// SendActivateEmailMail sends confirmation email to confirm new email address
func SendActivateEmailMail(u *user_model.User, email string) {
	if setting.MailService == nil {
		// No mail service configured
		return
	}
	locale := translation.NewLocale(u.Language)
	opts := &user_model.TimeLimitCodeOptions{Purpose: user_model.TimeLimitCodeActivateEmail, NewEmail: email}
	data := map[string]any{
		"locale":          locale,
		"DisplayName":     u.DisplayName(),
		"ActiveCodeLives": timeutil.MinutesToFriendly(setting.Service.ActiveCodeLives, locale),
		"Code":            user_model.GenerateUserTimeLimitCode(opts, u),
		"Email":           email,
		"Language":        locale.Language(),
	}

	subject := renderMailSubject(mailAuthActivateEmail, data, locale.TrString("mail.activate_email"))
	var content bytes.Buffer

	if err := LoadedTemplates().BodyTemplates.ExecuteTemplate(&content, string(mailAuthActivateEmail), data); err != nil {
		log.Error("Template: %v", err)
		return
	}

	msg := sender_service.NewMessage(email, subject, content.String())
	msg.Info = fmt.Sprintf("UID: %d, activate email", u.ID)

	SendAsync(msg)
}

// SendRegisterNotifyMail triggers a notify e-mail by admin created a account.
func SendRegisterNotifyMail(u *user_model.User) {
	if setting.MailService == nil || !u.IsMailable() {
		return
	}
	locale := translation.NewLocale(u.Language)

	data := map[string]any{
		"locale":      locale,
		"DisplayName": u.DisplayName(),
		"Username":    u.Name,
		"Language":    locale.Language(),
	}

	subject := renderMailSubject(mailAuthRegisterNotify, data, locale.TrString("mail.register_notify", setting.AppName))
	var content bytes.Buffer

	if err := LoadedTemplates().BodyTemplates.ExecuteTemplate(&content, string(mailAuthRegisterNotify), data); err != nil {
		log.Error("Template: %v", err)
		return
	}

	msg := sender_service.NewMessage(u.EmailTo(), subject, content.String())
	msg.Info = fmt.Sprintf("UID: %d, registration notify", u.ID)

	SendAsync(msg)
}

// SendAccountActivatedMail tells the user that an administrator has activated the account
func SendAccountActivatedMail(u *user_model.User) {
	if setting.MailService == nil || !u.IsMailable() || u.ProhibitLogin {
		return
	}
	locale := translation.NewLocale(u.Language)
	sendUserMail(u.Language, u, mailAuthActivated, "", locale.TrString("mail.account_activated", setting.AppName), "account activated")
}

// SendNewUserMailToAdmins tells the site administrators that a user has registered
func SendNewUserMailToAdmins(ctx context.Context, u *user_model.User) {
	if setting.MailService == nil || !setting.Admin.SendNotificationEmailOnNewUser {
		return
	}

	admins, err := user_model.GetMailableAdmins(ctx)
	if err != nil {
		log.Error("GetMailableAdmins: %v", err)
		return
	}

	for _, admin := range admins {
		locale := translation.NewLocale(admin.Language)
		data := map[string]any{
			"locale":        locale,
			"DisplayName":   admin.DisplayName(),
			"Username":      u.Name,
			"Email":         u.Email,
			"Created":       u.CreatedUnix.Format("2006-01-02 15:04:05 MST"),
			"IsActive":      u.IsActive,
			"ManualConfirm": setting.Service.RegisterManualConfirm,
			"Link":          fmt.Sprintf("%s-/admin/users/%d", setting.AppURL, u.ID),
			"Language":      locale.Language(),
		}
		subject := renderMailSubject(mailAuthAdminNewUser, data, locale.TrString("mail.admin_new_user.subject", u.Name))

		var content bytes.Buffer
		if err := LoadedTemplates().BodyTemplates.ExecuteTemplate(&content, string(mailAuthAdminNewUser), data); err != nil {
			log.Error("Template: %v", err)
			return
		}

		msg := sender_service.NewMessage(admin.EmailTo(), subject, content.String())
		msg.Info = fmt.Sprintf("UID: %d, new user notification", u.ID)
		SendAsync(msg)
	}
}
