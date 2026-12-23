// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"context"
	"fmt"
	"strconv"
	"time"

	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/timeutil"
)

const (
	authMailCooldownSeconds    = 3 * 60
	verificationMailDailyLimit = 50
)

type VerificationMailResult int

const (
	VerificationMailAllowed VerificationMailResult = iota + 1
	VerificationMailCooldown
	VerificationMailDailyLimitReached
)

// keyed by ID because users can rename themselves
func verificationMailCooldownKey(u *user_model.User) string {
	return fmt.Sprintf("verification_mail_cooldown_%d", u.ID)
}

// password resets need their own cooldown: anyone can request them, so a shared one could be used
// to stop the user from verifying an email address
func passwordResetMailCooldownKey(u *user_model.User) string {
	return fmt.Sprintf("password_reset_mail_cooldown_%d", u.ID)
}

// the date is part of the key so that the count starts over every day (UTC)
func verificationMailCountKey(u *user_model.User) string {
	return fmt.Sprintf("verification_mail_count_%d_%s", u.ID, timeutil.TimeStampNow().AsTimeInLocation(time.UTC).Format(time.DateOnly))
}

func getVerificationMailCount(key string) int {
	value, _ := cache.GetCache().Get(key)
	count, _ := strconv.Atoi(value)
	return count
}

func putVerificationMailCount(key string, count int) error {
	return cache.GetCache().Put(key, strconv.Itoa(count), 24*60*60)
}

// AcquireVerificationMail must be called before sending a mail that verifies an email address of the user.
// The mail may only be sent if the result is VerificationMailAllowed.
func AcquireVerificationMail(ctx context.Context, u *user_model.User) (result VerificationMailResult, err error) {
	key := verificationMailCooldownKey(u)
	err = globallock.LockAndDo(ctx, key, func(ctx context.Context) error {
		countKey := verificationMailCountKey(u)
		count := getVerificationMailCount(countKey)
		if count >= verificationMailDailyLimit {
			result = VerificationMailDailyLimitReached
			return nil
		}
		if cache.GetCache().IsExist(key) {
			result = VerificationMailCooldown
			return nil
		}
		if err := putVerificationMailCount(countKey, count+1); err != nil {
			return err
		}
		if err := cache.GetCache().Put(key, "1", authMailCooldownSeconds); err != nil {
			return err
		}
		result = VerificationMailAllowed
		return nil
	})
	return result, err
}

// ReleaseVerificationMail undoes a successful AcquireVerificationMail when no mail was sent
func ReleaseVerificationMail(ctx context.Context, u *user_model.User) error {
	key := verificationMailCooldownKey(u)
	return globallock.LockAndDo(ctx, key, func(ctx context.Context) error {
		cache.Remove(key)
		countKey := verificationMailCountKey(u)
		return putVerificationMailCount(countKey, max(getVerificationMailCount(countKey)-1, 0))
	})
}

// AcquirePasswordResetMail must be called before sending a password reset mail to the user.
// It returns false if a mail was requested recently and no other may be sent yet.
// Password resets have no daily limit: anyone can request them, so it could be used to lock out the user.
func AcquirePasswordResetMail(ctx context.Context, u *user_model.User) (acquired bool, err error) {
	key := passwordResetMailCooldownKey(u)
	err = globallock.LockAndDo(ctx, key, func(ctx context.Context) error {
		if cache.GetCache().IsExist(key) {
			return nil
		}
		if err := cache.GetCache().Put(key, "1", authMailCooldownSeconds); err != nil {
			return err
		}
		acquired = true
		return nil
	})
	return acquired, err
}

// IsVerificationMailCooldownActive reports whether the user has to wait before requesting another verification mail
func IsVerificationMailCooldownActive(u *user_model.User) bool {
	return cache.GetCache().IsExist(verificationMailCooldownKey(u))
}

// ResetVerificationMailCooldown allows the user to request another verification mail immediately
func ResetVerificationMailCooldown(u *user_model.User) {
	cache.Remove(verificationMailCooldownKey(u))
}
