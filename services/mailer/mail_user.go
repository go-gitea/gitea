// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mailer

import (
	"bytes"
	"fmt"
	"maps"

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

	mailSecurityPasswordChanged     templates.TplName = "mail/user/security/password_changed"
	mailSecurityPrimaryEmailChanged templates.TplName = "mail/user/security/primary_email_changed"
	mailSecurityTwoFactorEnabled    templates.TplName = "mail/user/security/twofa_enabled"
	mailSecurityTwoFactorDisabled   templates.TplName = "mail/user/security/twofa_disabled"
	mailSecurityKeysRemoved         templates.TplName = "mail/user/security/keys_removed"
	mailSecurityKeyAdded            templates.TplName = "mail/user/security/key_added"
	mailSecurityRecoveryKeyChanged  templates.TplName = "mail/user/security/twofa_recovery_key_regenerated"
)

// sendUserMail sends a mail to the user
func sendUserMail(language string, u *user_model.User, tpl templates.TplName, code, subject, info string) {
	locale := translation.NewLocale(language)
	data := map[string]any{
		"locale":            locale,
		"DisplayName":       u.DisplayName(),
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

// sendSecurityNotifyMail tells the owner of an account that something security-related has changed on it.
// These mails are not covered by the user's notification preference, the owner must always learn about such a change.
// The mail goes to the given address, or to the user's primary address if none is given.
func sendSecurityNotifyMail(u *user_model.User, to string, tpl templates.TplName, subjectKey, info string, extraData map[string]any) {
	if setting.MailService == nil || !u.IsMailable() {
		return
	}
	if to == "" {
		to = u.EmailTo()
	}
	locale := translation.NewLocale(u.Language)

	data := map[string]any{
		"locale":      locale,
		"DisplayName": u.DisplayName(),
		"Username":    u.Name,
		"Language":    locale.Language(),
	}
	maps.Copy(data, extraData)

	subject := renderMailSubject(tpl, data, locale.TrString(subjectKey))
	var content bytes.Buffer

	if err := LoadedTemplates().BodyTemplates.ExecuteTemplate(&content, string(tpl), data); err != nil {
		log.Error("Template: %v", err)
		return
	}

	msg := sender_service.NewMessage(to, subject, content.String())
	msg.Info = fmt.Sprintf("UID: %d, %s", u.ID, info)

	SendAsync(msg)
}

// SendPasswordChangedMail tells the user that the password of the account has been changed.
func SendPasswordChangedMail(u *user_model.User) {
	sendSecurityNotifyMail(u, "", mailSecurityPasswordChanged, "mail.security.password_changed", "password changed", nil)
}

// SendPrimaryEmailChangedMail tells the user that the primary email address of the account has been changed.
// It is sent to the old address, because that is the one the owner of the account still controls for sure.
func SendPrimaryEmailChangedMail(u *user_model.User, oldEmail, newEmail string) {
	if oldEmail == "" {
		return
	}
	sendSecurityNotifyMail(u, oldEmail, mailSecurityPrimaryEmailChanged, "mail.security.primary_email_changed", "primary email changed", map[string]any{
		"OldEmail": oldEmail,
		"NewEmail": newEmail,
	})
}

// SendTwoFactorEnabledMail tells the user that two-factor authentication has been enabled for the account.
func SendTwoFactorEnabledMail(u *user_model.User) {
	sendSecurityNotifyMail(u, "", mailSecurityTwoFactorEnabled, "mail.security.twofa_enabled", "two-factor enabled", nil)
}

// SendTwoFactorDisabledMail tells the user that two-factor authentication has been disabled for the account.
func SendTwoFactorDisabledMail(u *user_model.User) {
	sendSecurityNotifyMail(u, "", mailSecurityTwoFactorDisabled, "mail.security.twofa_disabled", "two-factor disabled", nil)
}

// SendSecurityKeysRemovedMail tells the user that the security keys with the given names have been removed from the account.
func SendSecurityKeysRemovedMail(u *user_model.User, keyNames ...string) {
	if len(keyNames) == 0 {
		return
	}
	sendSecurityNotifyMail(u, "", mailSecurityKeysRemoved, "mail.security.keys_removed", "security keys removed", map[string]any{
		"KeyNames": keyNames,
	})
}

// SendSecurityKeyAddedMail tells the user that a security key with the given name has been added to the account.
// A security key is also a passkey: whoever holds it can sign in without the password.
func SendSecurityKeyAddedMail(u *user_model.User, keyName string) {
	sendSecurityNotifyMail(u, "", mailSecurityKeyAdded, "mail.security.key_added", "security key added", map[string]any{
		"KeyName": keyName,
	})
}

// SendTwoFactorRecoveryKeyRegeneratedMail tells the user that the recovery key (scratch token) of the two-factor authentication has been replaced.
// The recovery key passes the second factor, so a new one is as sensitive as disabling the two-factor authentication.
func SendTwoFactorRecoveryKeyRegeneratedMail(u *user_model.User) {
	sendSecurityNotifyMail(u, "", mailSecurityRecoveryKeyChanged, "mail.security.twofa_recovery_key_regenerated", "two-factor recovery key regenerated", nil)
}
