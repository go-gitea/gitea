// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package ldap

import (
	"context"

	user_model "gitea.dev/models/user"
)

// composeFullName composes a firstname surname or username
func composeFullName(firstname, surname, username string) string {
	switch {
	case firstname == "" && surname == "":
		return username
	case firstname == "":
		return surname
	case surname == "":
		return firstname
	default:
		return firstname + " " + surname
	}
}

// resolveLDAPUsername returns rawUsername if it is already a usable Gitea username.
// Otherwise it attempts to normalize rawUsername and returns the normalized name only
// if it is usable and not already taken by another user.
func resolveLDAPUsername(ctx context.Context, rawUsername string) (string, error) {
	if user_model.IsUsableUsername(rawUsername) == nil {
		return rawUsername, nil
	}
	normalized, err := user_model.NormalizeUserName(rawUsername)
	if err != nil || normalized == "" || user_model.IsUsableUsername(normalized) != nil {
		return rawUsername, nil
	}
	exists, err := user_model.IsUserExist(ctx, 0, normalized)
	if err != nil {
		return "", err
	}
	if exists {
		return rawUsername, nil
	}
	return normalized, nil
}
