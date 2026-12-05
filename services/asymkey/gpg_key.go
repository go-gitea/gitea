// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package asymkey

import (
	"context"
	"errors"

	asymkey_model "gitea.dev/models/asymkey"
	audit_model "gitea.dev/models/audit"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/services/audit"
)

var ErrGPGKeyExternallyManaged = errors.New("GPG key is externally managed for this user")

// ManagedGPGSourceID returns the user's login source ID if that source synchronizes GPG keys, else 0.
func ManagedGPGSourceID(ctx context.Context, user *user_model.User) (int64, error) {
	if user.LoginSource == 0 {
		return 0, nil
	}
	source, err := auth_model.GetSourceByID(ctx, user.LoginSource)
	if auth_model.IsErrSourceNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if provider, ok := source.Cfg.(auth_model.GPGKeyProvider); ok && provider.ProvidesGPGKeys() {
		return source.ID, nil
	}
	return 0, nil
}

// DeleteGPGKey deletes a user's GPG key unless their login source manages it.
func DeleteGPGKey(ctx context.Context, user *user_model.User, id int64) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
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
		if managedSourceID != 0 && key.LoginSourceID == managedSourceID {
			return ErrGPGKeyExternallyManaged
		}
		if err := asymkey_model.DeleteGPGKey(ctx, user, id); err != nil {
			return err
		}
		audit.Record(ctx, audit_model.UserKeyGPGRemove, user, "gpg_key_id", key.KeyID)
		return nil
	})
}
