// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package asymkey

import (
	"context"

	asymkey_model "gitea.dev/models/asymkey"
	audit_model "gitea.dev/models/audit"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
)

var ErrGPGKeyExternallyManaged = util.NewPermissionDeniedErrorf("GPG key is externally managed for this user")

func ManagedGPGSourceID(ctx context.Context, user *user_model.User) (int64, error) {
	if user.LoginSource == 0 {
		return 0, nil
	}
	source, found, err := db.GetByID[auth_model.Source](ctx, user.LoginSource)
	if err != nil || !found {
		return 0, err
	}
	if provider, ok := source.Cfg.(auth_model.GPGKeyProvider); ok && provider.ProvidesGPGKeys() {
		return source.ID, nil
	}
	return 0, nil
}

func DeleteGPGKey(ctx context.Context, user *user_model.User, id int64) error {
	key, err := asymkey_model.GetGPGKeyForUserByID(ctx, user.ID, id)
	if asymkey_model.IsErrGPGKeyNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	managedSourceID, err := ManagedGPGSourceID(ctx, user)
	if err != nil {
		return err
	}
	if key.IsManagedBy(managedSourceID) {
		return ErrGPGKeyExternallyManaged
	}
	return removeGPGKey(ctx, user, key)
}

func removeGPGKey(ctx context.Context, user *user_model.User, key *asymkey_model.GPGKey) error {
	if err := asymkey_model.DeleteGPGKey(ctx, key); err != nil {
		return err
	}
	audit.Record(ctx, audit_model.UserKeyGPGRemove, user, "gpg_key_id", key.KeyID)
	return nil
}
