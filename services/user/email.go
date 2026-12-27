// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"context"
	"errors"
	"strings"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
)

// ReplacePrimaryEmailAddress replaces the user's primary email address with the given email address.
// It also updates the user's email field to match the new primary email address.
func ReplacePrimaryEmailAddress(ctx context.Context, u *user_model.User, emailStr string) error {
	// FIXME: this check is from old logic, but it is not right, there are far more user types, not only "organization"
	if u.IsOrganization() {
		return util.NewInvalidArgumentErrorf("user %s is an organization", u.Name)
	}

	if strings.EqualFold(u.Email, emailStr) {
		return nil
	}

	if err := user_model.ValidateEmail(emailStr); err != nil {
		return err
	}

	var newEmail *user_model.EmailAddress
	if err := db.WithTx(ctx, func(ctx context.Context) error {
		// Check if address exists already
		email, err := user_model.GetEmailAddressByEmail(ctx, emailStr)
		if err != nil && !errors.Is(err, util.ErrNotExist) {
			return err
		}
		if email != nil {
			if email.IsPrimary && email.UID == u.ID {
				return nil
			}
			return user_model.ErrEmailAlreadyUsed{Email: emailStr}
		}

		// Remove old primary address
		primary, err := user_model.GetPrimaryEmailAddressOfUser(ctx, u.ID)
		if err != nil {
			return err
		}
		if _, err := db.DeleteByID[user_model.EmailAddress](ctx, primary.ID); err != nil {
			return err
		}

		// Insert new primary address
		newEmail = &user_model.EmailAddress{
			UID:         u.ID,
			Email:       emailStr,
			IsActivated: u.IsActive || primary.IsActivated, // an account pending activation stays pending until the new address is confirmed
			IsPrimary:   true,
		}
		if _, err := user_model.InsertEmailAddress(ctx, newEmail); err != nil {
			return err
		}

		u.Email = emailStr
		return user_model.UpdateUserCols(ctx, u, "email")
	}); err != nil {
		return err
	}

	if newEmail != nil {
		audit.Record(ctx, audit_model.UserEmailPrimaryChange, u, "email", newEmail.Email)
	}

	return nil
}

func AddEmailAddresses(ctx context.Context, u *user_model.User, emailsToAdd []string) error {
	return addEmailAddresses(ctx, u, emailsToAdd, false)
}

func AdminAddEmailAddress(ctx context.Context, u *user_model.User, emailStr string) error {
	return addEmailAddresses(ctx, u, []string{emailStr}, true)
}

func addEmailAddresses(ctx context.Context, u *user_model.User, emailsToAdd []string, isAdmin bool) error {
	if u.IsOrganization() {
		return util.NewInvalidArgumentErrorf("user %s is an organization", u.Name)
	}

	emails := make([]*user_model.EmailAddress, 0, len(emailsToAdd))

	// Audit only after the transaction committed, so a partial batch neither persists nor records.
	if err := db.WithTx(ctx, func(ctx context.Context) error {
		for _, emailStr := range emailsToAdd {
			if isAdmin {
				if err := user_model.ValidateEmailForAdmin(emailStr); err != nil {
					return err
				}
			} else if err := user_model.ValidateEmail(emailStr); err != nil {
				return err
			}

			// Check if address exists already
			email, err := user_model.GetEmailAddressByEmail(ctx, emailStr)
			if err != nil && !errors.Is(err, util.ErrNotExist) {
				return err
			}
			if email != nil {
				return user_model.ErrEmailAlreadyUsed{Email: emailStr}
			}

			// Insert new address
			email = &user_model.EmailAddress{
				UID:         u.ID,
				Email:       emailStr,
				IsActivated: isAdmin || !setting.Service.RegisterEmailConfirm,
				IsPrimary:   false,
			}
			if _, err := user_model.InsertEmailAddress(ctx, email); err != nil {
				return err
			}

			emails = append(emails, email)
		}

		return nil
	}); err != nil {
		return err
	}

	for _, email := range emails {
		audit.Record(ctx, audit_model.UserEmailAdd, u, "email", email.Email)
	}

	return nil
}

func DeleteEmailAddresses(ctx context.Context, u *user_model.User, emailsToRemove []string) error {
	emails := make([]*user_model.EmailAddress, 0, len(emailsToRemove))

	// Audit only after the transaction committed, so a partial batch neither persists nor records.
	if err := db.WithTx(ctx, func(ctx context.Context) error {
		for _, emailStr := range emailsToRemove {
			// Check if address exists
			email, err := user_model.GetEmailAddressOfUser(ctx, emailStr, u.ID)
			if err != nil {
				return err
			}
			if email.IsPrimary {
				return user_model.ErrPrimaryEmailCannotDelete{Email: emailStr}
			}

			// Remove address
			if _, err := db.DeleteByID[user_model.EmailAddress](ctx, email.ID); err != nil {
				return err
			}

			emails = append(emails, email)
		}

		return nil
	}); err != nil {
		return err
	}

	for _, email := range emails {
		audit.Record(ctx, audit_model.UserEmailRemove, u, "email", email.Email)
	}

	return nil
}
