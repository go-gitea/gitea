// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package asymkey

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	asymkey_model "gitea.dev/models/asymkey"
	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/log"
	"gitea.dev/services/audit"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"xorm.io/builder"
)

// armorGPGPublicKey is Entity.Serialize with sorted identities, so an unchanged key always yields the same armor.
func armorGPGPublicKey(entity *openpgp.Entity) (string, error) {
	var content strings.Builder
	writer, _ := armor.Encode(&content, openpgp.PublicKeyType, nil)
	packets := []interface{ Serialize(io.Writer) error }{entity.PrimaryKey}
	for _, sig := range entity.Revocations {
		packets = append(packets, sig)
	}
	for _, sig := range entity.Signatures {
		packets = append(packets, sig)
	}
	for _, name := range slices.Sorted(maps.Keys(entity.Identities)) {
		identity := entity.Identities[name]
		packets = append(packets, identity.UserId)
		for _, sig := range identity.Signatures {
			packets = append(packets, sig)
		}
	}
	for _, sub := range entity.Subkeys {
		packets = append(packets, sub.PublicKey)
		for _, sig := range sub.Revocations {
			packets = append(packets, sig)
		}
		packets = append(packets, sub.Sig)
	}
	for _, pkt := range packets {
		if err := pkt.Serialize(writer); err != nil {
			return "", err
		}
	}
	_ = writer.Close()
	return content.String(), nil
}

func SynchronizeGPGKeys(ctx context.Context, user *user_model.User, sourceID int64, values []string) error {
	entities := make(map[string]*openpgp.Entity)
	for _, value := range values {
		keys, err := asymkey_model.CheckArmoredGPGKeyString(value)
		if err != nil {
			log.Warn("SynchronizeGPGKeys: skipping invalid GPG key of user %s: %v", user.Name, err)
			continue
		}
		for _, entity := range keys {
			entities[entity.PrimaryKey.KeyIdString()] = entity
		}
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
			kept := make(map[string]*asymkey_model.GPGKey, len(managed))
			for _, key := range managed {
				if _, present := entities[key.KeyID]; present {
					kept[key.KeyID] = key
					continue
				}
				if err := asymkey_model.DeleteGPGKey(ctx, user, key.ID); err != nil {
					return err
				}
				audit.RecordAs(ctx, actor, audit_model.UserKeyGPGRemove, user, "gpg_key_id", key.KeyID)
			}

			for id, entity := range entities {
				existing := kept[id]
				if existing == nil {
					other, found, err := db.Get[asymkey_model.GPGKey](ctx, builder.Eq{"key_id": id})
					if err != nil {
						return err
					}
					if found {
						if other.OwnerID != user.ID {
							log.Warn("SynchronizeGPGKeys: skipping GPG key %s of user %s, it is used by another user", id, user.Name)
						}
						continue
					}
				}
				content, err := armorGPGPublicKey(entity)
				if err != nil {
					return err
				}
				if existing != nil {
					imported, err := asymkey_model.GetGPGImportByKeyID(ctx, id)
					if err != nil {
						return err
					}
					if imported.Content == content {
						continue
					}
				}
				err = asymkey_model.StoreGPGKeyFromSource(ctx, user.ID, sourceID, entity, content, existing)
				if asymkey_model.IsErrGPGNoEmailFound(err) || asymkey_model.IsErrGPGKeyIDAlreadyUsed(err) {
					log.Warn("SynchronizeGPGKeys: skipping GPG key %s of user %s: %v", id, user.Name, err)
					continue
				}
				if err != nil {
					return err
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
