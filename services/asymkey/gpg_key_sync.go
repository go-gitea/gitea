// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package asymkey

import (
	"context"
	"fmt"

	asymkey_model "gitea.dev/models/asymkey"
	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/log"
	"gitea.dev/services/audit"

	"github.com/ProtonMail/go-crypto/openpgp"
)

func SynchronizeGPGKeys(ctx context.Context, user *user_model.User, sourceID int64, values []string) error {
	var parsed []*openpgp.Entity
	for _, value := range values {
		keys, err := asymkey_model.CheckArmoredGPGKeyString(value)
		if err != nil {
			log.Warn("SynchronizeGPGKeys: skipping invalid GPG key of user %s: %v", user.Name, err)
			continue
		}
		parsed = append(parsed, keys...)
	}
	entities := make(map[string]*openpgp.Entity, len(parsed))
	for _, entity := range asymkey_model.CoalesceGPGEntities(parsed) {
		entities[entity.PrimaryKey.KeyIdString()] = entity
	}

	managedOpts := asymkey_model.FindGPGKeyOptions{OwnerID: user.ID, LoginSourceID: sourceID}
	if len(entities) == 0 {
		if has, err := db.Exist[asymkey_model.GPGKey](ctx, managedOpts.ToConds()); err != nil || !has {
			return err
		}
	}

	return globallock.LockAndDo(ctx, fmt.Sprintf("gpg_key_sync_%d", user.ID), func(ctx context.Context) error { // sign-in and scheduled sync can run concurrently
		return db.WithTx(ctx, func(ctx context.Context) error {
			managed, err := db.Find[asymkey_model.GPGKey](ctx, managedOpts)
			if err != nil {
				return err
			}
			actor := user_model.NewAuthSourceUser()
			remove := func(key *asymkey_model.GPGKey) error {
				if err := asymkey_model.DeleteGPGKey(ctx, key); err != nil {
					return err
				}
				audit.RecordAs(ctx, actor, audit_model.UserKeyGPGRemove, user, "gpg_key_id", key.KeyID)
				return nil
			}
			kept := make(map[string]*asymkey_model.GPGKey, len(managed))
			for _, key := range managed {
				if _, present := entities[key.KeyID]; present {
					kept[key.KeyID] = key
				} else if err := remove(key); err != nil {
					return err
				}
			}

			for id, entity := range entities {
				existing := kept[id]
				changed, err := asymkey_model.StoreGPGKeyFromSource(ctx, user.ID, sourceID, entity, existing)
				if asymkey_model.IsErrGPGNoEmailFound(err) || asymkey_model.IsErrGPGKeyIDAlreadyUsed(err) {
					log.Warn("SynchronizeGPGKeys: skipping GPG key %s of user %s: %v", id, user.Name, err)
					if existing != nil {
						if err := remove(existing); err != nil {
							return err
						}
					}
					continue
				}
				if err != nil {
					return err
				}
				if !changed {
					continue
				}
				if existing != nil {
					audit.RecordAs(ctx, actor, audit_model.UserKeyGPGRemove, user, "gpg_key_id", id)
				}
				audit.RecordAs(ctx, actor, audit_model.UserKeyGPGAdd, user, "gpg_key_id", id)
			}
			return nil
		})
	})
}
