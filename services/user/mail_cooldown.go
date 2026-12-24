// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"context"
	"fmt"
	"strconv"

	audit_model "gitea.dev/models/audit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
	"gitea.dev/services/mailer"
)

const (
	mailCooldownSeconds        = 3 * timeutil.Minute
	verificationMailDailyLimit = 50
)

func verificationMailCooldownKey(u *user_model.User) string {
	return fmt.Sprintf("verification_mail_cooldown_%d", u.ID) // not the name, renaming must not end the cooldown
}

// AcquireVerificationMail must succeed before a verification mail is sent to the user
func AcquireVerificationMail(ctx context.Context, u *user_model.User) error {
	cooldownKey := verificationMailCooldownKey(u)
	return globallock.LockAndDo(ctx, cooldownKey, func(ctx context.Context) error {
		countKey := fmt.Sprintf("verification_mail_count_%d_%s", u.ID, timeutil.TimeStampNow().FormatDate())
		value, _ := cache.GetCache().Get(countKey)
		count, _ := strconv.Atoi(value)
		if count >= verificationMailDailyLimit {
			return util.ErrorWrapTranslatable(util.ErrUnprocessableContent, "auth.verification_mail_daily_limit")
		}
		if IsVerificationMailCooldownActive(u) {
			return util.ErrorWrapTranslatable(util.ErrUnprocessableContent, "auth.resent_limit_prompt")
		}
		if err := cache.GetCache().Put(countKey, strconv.Itoa(count+1), timeutil.Day); err != nil {
			return err
		}
		return cache.GetCache().Put(cooldownKey, "1", mailCooldownSeconds)
	})
}

func IsVerificationMailCooldownActive(u *user_model.User) bool {
	return cache.GetCache().IsExist(verificationMailCooldownKey(u))
}

func ResetVerificationMailCooldown(u *user_model.User) {
	cache.Remove(verificationMailCooldownKey(u))
}

// SendPasswordResetMail sends nothing if the primary address is unconfirmed or the cooldown is active
func SendPasswordResetMail(ctx context.Context, u *user_model.User) error {
	primaryEmail, err := user_model.GetPrimaryEmailAddressOfUser(ctx, u.ID)
	if err != nil {
		return err
	}
	if !u.IsActive || (setting.Service.RegisterEmailConfirm && !primaryEmail.IsActivated) {
		return nil
	}
	key := fmt.Sprintf("password_reset_mail_cooldown_%d", u.ID) // not shared with verification mails, anyone can request a reset
	return globallock.LockAndDo(ctx, key, func(ctx context.Context) error {
		if cache.GetCache().IsExist(key) {
			return nil
		}
		if err := cache.GetCache().Put(key, "1", mailCooldownSeconds); err != nil {
			return err
		}
		mailer.SendResetPasswordMail(u)
		// the request is unauthenticated, so the affected account is the only actor
		// we can name; the recorded IP address carries the forensic signal
		audit.RecordAs(ctx, u, audit_model.UserPasswordResetRequest, u)
		return nil
	})
}
