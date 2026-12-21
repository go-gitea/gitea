// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package asymkey

import (
	"context"
	"io"
	"maps"
	"slices"
	"strings"

	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"xorm.io/builder"
)

//   __________________  ________   ____  __.
//  /  _____/\______   \/  _____/  |    |/ _|____ ___.__.
// /   \  ___ |     ___/   \  ___  |      <_/ __ <   |  |
// \    \_\  \|    |   \    \_\  \ |    |  \  ___/\___  |
//  \______  /|____|    \______  / |____|__ \___  > ____|
//         \/                  \/          \/   \/\/
//    _____       .___  .___
//   /  _  \    __| _/__| _/
//	/  /_\  \  / __ |/ __ |
// /    |    \/ /_/ / /_/ |
// \____|__  /\____ \____ |
//         \/      \/    \/

// This file contains functions relating to adding GPG Keys

// addGPGKey add key, import and subkeys to database
func addGPGKey(ctx context.Context, key *GPGKey, content string) (err error) {
	// Add GPGKeyImport
	if err = db.Insert(ctx, &GPGKeyImport{
		KeyID:   key.KeyID,
		Content: content,
	}); err != nil {
		return err
	}
	// Save GPG primary key.
	if err = db.Insert(ctx, key); err != nil {
		return err
	}
	// Save GPG subs key.
	for _, subkey := range key.SubsKey {
		subkey.LoginSourceID = key.LoginSourceID
		if err := addGPGSubKey(ctx, subkey); err != nil {
			return err
		}
	}
	return nil
}

// addGPGSubKey add subkeys to database
func addGPGSubKey(ctx context.Context, key *GPGKey) (err error) {
	// Save GPG primary key.
	if err = db.Insert(ctx, key); err != nil {
		return err
	}
	// Save GPG subs key.
	for _, subkey := range key.SubsKey {
		if err := addGPGSubKey(ctx, subkey); err != nil {
			return err
		}
	}
	return nil
}

func CoalesceGPGEntities(ekeys []*openpgp.Entity) []*openpgp.Entity {
	id2key := map[string]*openpgp.Entity{}
	coalesced := make([]*openpgp.Entity, 0, len(ekeys))
	for _, ekey := range ekeys {
		id := ekey.PrimaryKey.KeyIdString()
		original, has := id2key[id]
		if !has {
			id2key[id] = ekey
			coalesced = append(coalesced, ekey)
			continue
		}
		// Coalesce this with the other one
		for _, subkey := range ekey.Subkeys {
			if subkey.PublicKey != nil && !slices.ContainsFunc(original.Subkeys, func(originalSubkey openpgp.Subkey) bool {
				return originalSubkey.PublicKey != nil && originalSubkey.PublicKey.KeyId == subkey.PublicKey.KeyId
			}) {
				original.Subkeys = append(original.Subkeys, subkey)
			}
		}
		for name, identity := range ekey.Identities {
			if _, has := original.Identities[name]; !has {
				original.Identities[name] = identity
			}
		}
	}
	return coalesced
}

// AddGPGKey adds new public key to database.
func AddGPGKey(ctx context.Context, ownerID int64, content, token, signature string) ([]*GPGKey, error) {
	ekeys, err := CheckArmoredGPGKeyString(content)
	if err != nil {
		return nil, err
	}

	return db.WithTx2(ctx, func(ctx context.Context) ([]*GPGKey, error) {
		keys := make([]*GPGKey, 0, len(ekeys))

		verified := false
		// Handle provided signature
		if signature != "" {
			signer, err := openpgp.CheckArmoredDetachedSignature(ekeys, strings.NewReader(token), strings.NewReader(signature), nil)
			if err != nil {
				signer, err = openpgp.CheckArmoredDetachedSignature(ekeys, strings.NewReader(token+"\n"), strings.NewReader(signature), nil)
			}
			if err != nil {
				signer, err = openpgp.CheckArmoredDetachedSignature(ekeys, strings.NewReader(token+"\r\n"), strings.NewReader(signature), nil)
			}
			if err != nil {
				if _, errSig := ExtractSignature(signature); errSig != nil { // CheckArmoredDetachedSignature hides unsupported-algorithm errors
					err = errSig
				}
				log.Debug("AddGPGKey CheckArmoredDetachedSignature failed: %v", err)
				return nil, ErrGPGInvalidTokenSignature{
					ID:      ekeys[0].PrimaryKey.KeyIdString(),
					Wrapped: err,
				}
			}
			ekeys = []*openpgp.Entity{signer}
			verified = true
		}

		for _, ekey := range CoalesceGPGEntities(ekeys) {
			// Key ID cannot be duplicated.
			has, err := db.GetEngine(ctx).Where("key_id=?", ekey.PrimaryKey.KeyIdString()).
				Get(new(GPGKey))
			if err != nil {
				return nil, err
			} else if has {
				return nil, ErrGPGKeyIDAlreadyUsed{ekey.PrimaryKey.KeyIdString()}
			}

			key, err := parseGPGKey(ctx, ownerID, ekey, verified)
			if err != nil {
				return nil, err
			}

			if err = addGPGKey(ctx, key, content); err != nil {
				return nil, err
			}
			keys = append(keys, key)
		}
		return keys, nil
	})
}

func lowerEmails(emails []*user_model.EmailAddress) []string {
	lowered := make([]string, len(emails))
	for i, email := range emails {
		lowered[i] = email.LowerEmail
	}
	return lowered
}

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

func StoreGPGKeyFromSource(ctx context.Context, ownerID, sourceID int64, entity *openpgp.Entity, existing *GPGKey) (changed bool, err error) {
	if existing == nil {
		keyID := entity.PrimaryKey.KeyIdString()
		other, found, err := db.Get[GPGKey](ctx, builder.Eq{"key_id": keyID})
		if err != nil {
			return false, err
		}
		if found && other.OwnerID != ownerID {
			return false, ErrGPGKeyIDAlreadyUsed{KeyID: keyID}
		}
		if found {
			return false, nil
		}
	}
	key, err := parseGPGKey(ctx, ownerID, entity, existing != nil && existing.Verified)
	if err != nil {
		return false, err
	}
	content, err := armorGPGPublicKey(entity)
	if err != nil {
		return false, err
	}
	if existing != nil {
		if key.Content != existing.Content { // a different key colliding on the key ID must not inherit Verified
			return false, ErrGPGKeyIDAlreadyUsed{KeyID: key.KeyID}
		}
		imported, err := GetGPGImportByKeyID(ctx, key.KeyID)
		if err != nil {
			return false, err
		}
		if imported.Content == content && util.SliceSortedEqual(lowerEmails(key.Emails), lowerEmails(existing.Emails)) {
			return false, nil
		}
	}
	key.LoginSourceID = sourceID
	return true, db.WithTx(ctx, func(ctx context.Context) error {
		if existing != nil {
			if err := deleteGPGKey(ctx, existing.KeyID); err != nil {
				return err
			}
		}
		return addGPGKey(ctx, key, content)
	})
}
