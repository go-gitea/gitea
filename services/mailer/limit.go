// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mailer

import (
	"context"
	"fmt"
	"strconv"

	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
)

const dailyMailLimit = 50 // for mails to addresses that the sending user may not own

func verificationMailCooldownKey(u *user_model.User) string {
	return fmt.Sprintf("verification_mail_cooldown_%d", u.ID)
}

func AcquireDailyMail(ctx context.Context, u *user_model.User) error {
	key := fmt.Sprintf("daily_mail_count_%d_%s", u.ID, timeutil.TimeStampNow().FormatDate())
	return globallock.LockAndDo(ctx, key, func(context.Context) error {
		value, _ := cache.GetCache().Get(key)
		count, _ := strconv.Atoi(value)
		if count >= dailyMailLimit {
			return util.ErrorWrapTranslatable(util.ErrUnprocessableContent, "form.daily_mail_limit")
		}
		return cache.GetCache().Put(key, strconv.Itoa(count+1), timeutil.Day)
	})
}

func AcquireVerificationMail(ctx context.Context, u *user_model.User) error {
	key := verificationMailCooldownKey(u)
	return globallock.LockAndDo(ctx, key, func(ctx context.Context) error {
		if IsVerificationMailCooldownActive(u) {
			return util.ErrorWrapTranslatable(util.ErrUnprocessableContent, "auth.resent_limit_prompt")
		}
		if err := AcquireDailyMail(ctx, u); err != nil {
			return err
		}
		return cache.GetCache().Put(key, "1", 3*timeutil.Minute)
	})
}

func IsVerificationMailCooldownActive(u *user_model.User) bool {
	return cache.GetCache().IsExist(verificationMailCooldownKey(u))
}

func ResetVerificationMailCooldown(u *user_model.User) {
	cache.Remove(verificationMailCooldownKey(u))
}
