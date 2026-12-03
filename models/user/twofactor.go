// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"context"
	"fmt"

	"gitea.dev/models/auth"
)

// LoginSourceSkipsLocalTwoFactor returns whether the user's login source skips local 2FA.
func LoginSourceSkipsLocalTwoFactor(ctx context.Context, u *User) (bool, error) {
	if u == nil || u.IsLocal() {
		return false, nil
	}
	source, err := auth.GetSourceByID(ctx, u.LoginSource)
	if err != nil {
		if auth.IsErrSourceNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("LoginSourceSkipsLocalTwoFactor: %w", err)
	}
	return source.TwoFactorShouldSkipForPasswordAuth(), nil
}

// NeedsLocalTwoFactorAuth returns whether an individual user must enroll in local 2FA.
func NeedsLocalTwoFactorAuth(ctx context.Context, u *User) (bool, error) {
	if u == nil || !u.IsIndividual() { // system doers like Actions tasks or deploy-keys can never enroll 2FA
		return false, nil
	}
	has, err := auth.HasTwoFactorOrWebAuthn(ctx, u.ID)
	if err != nil {
		return false, fmt.Errorf("NeedsLocalTwoFactorAuth: %w", err)
	}
	if has {
		return false, nil
	}
	skip, err := LoginSourceSkipsLocalTwoFactor(ctx, u)
	if err != nil {
		return false, err
	}
	return !skip, nil
}
