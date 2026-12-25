// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"context"
	"fmt"

	audit_model "gitea.dev/models/audit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/services/audit"
	"gitea.dev/services/mailer"
)

func RequestPasswordReset(ctx context.Context, u *user_model.User) error {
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
		if err := cache.GetCache().Put(key, "1", 3*timeutil.Minute); err != nil {
			return err
		}
		mailer.SendResetPasswordMail(u)
		audit.RecordAs(ctx, u, audit_model.UserPasswordResetRequest, u) // unauthenticated, so the affected account is the only known actor
		return nil
	})
}
