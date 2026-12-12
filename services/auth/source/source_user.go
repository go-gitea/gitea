// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package source

import (
	"context"

	audit_model "gitea.dev/models/audit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	"gitea.dev/services/audit"
)

// CreateAuthSourceUser creates a new active user provisioned by an external auth source
// and records the corresponding audit event attributed to the auth source.
func CreateAuthSourceUser(ctx context.Context, user *user_model.User, isRestricted optional.Option[bool]) error {
	overwriteDefault := &user_model.CreateUserOverwriteOptions{
		IsRestricted: isRestricted,
		IsActive:     optional.Some(true),
	}
	if err := user_model.CreateUser(ctx, user, &user_model.Meta{}, overwriteDefault); err != nil {
		return err
	}
	audit.RecordAs(ctx, user_model.NewAuthSourceUser(), audit_model.UserCreate, user)
	return nil
}
