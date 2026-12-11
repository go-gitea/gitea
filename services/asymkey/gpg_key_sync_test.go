// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package asymkey_test

import (
	"strings"
	"testing"

	asymkey_model "gitea.dev/models/asymkey"
	audit_model "gitea.dev/models/audit"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/services/asymkey"
	"gitea.dev/services/auth/source/ldap"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSynchronizeGPGKeys(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	const ownerID, otherSourceID int64 = 2, 42
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: ownerID})
	source := &auth_model.Source{Type: auth_model.LDAP, Name: "test LDAP", Cfg: &ldap.Source{AttributeGPGPublicKey: "gpgPublicKey"}}
	require.NoError(t, auth_model.CreateSource(ctx, source))
	sourceID := source.ID
	defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()

	config := &packet.Config{Algorithm: packet.PubKeyAlgoEdDSA}
	newEntity := func(email string) *openpgp.Entity {
		t.Helper()
		entity, err := openpgp.NewEntity("LDAP test", "", email, config)
		require.NoError(t, err)
		return entity
	}
	armorKey := func(entity *openpgp.Entity) string {
		t.Helper()
		var armored strings.Builder
		writer, err := armor.Encode(&armored, openpgp.PublicKeyType, nil)
		require.NoError(t, err)
		require.NoError(t, entity.Serialize(writer))
		require.NoError(t, writer.Close())
		return armored.String()
	}

	manualEntity := newEntity("user2@example.com")
	manualID, manual := manualEntity.PrimaryKey.KeyIdString(), armorKey(manualEntity)
	managedEntity := newEntity("user2@example.com")
	managedID, managed := managedEntity.PrimaryKey.KeyIdString(), armorKey(managedEntity)
	wrongEmailEntity := newEntity("user1@example.com")
	_, err := asymkey_model.AddGPGKey(ctx, ownerID, manual, "", "")
	require.NoError(t, err)
	const otherID = "0000000000000042"
	require.NoError(t, db.Insert(ctx, &asymkey_model.GPGKey{OwnerID: ownerID, LoginSourceID: otherSourceID, KeyID: otherID}))

	require.NoError(t, asymkey.SynchronizeGPGKeys(ctx, user, sourceID, []string{managed, manual, managed, armorKey(wrongEmailEntity), "invalid armor"}))
	unittest.AssertNotExistsBean(t, &asymkey_model.GPGKey{KeyID: wrongEmailEntity.PrimaryKey.KeyIdString()})
	key := unittest.AssertExistsAndLoadBean(t, &asymkey_model.GPGKey{KeyID: managedID, LoginSourceID: sourceID})
	assert.False(t, key.Verified)
	require.NoError(t, key.LoadSubKeys(ctx))
	require.Len(t, key.SubsKey, 1)
	subkeyID := key.SubsKey[0].KeyID

	user.LoginSource = sourceID
	for _, id := range []int64{key.ID, key.SubsKey[0].ID} {
		require.ErrorIs(t, asymkey.DeleteGPGKey(ctx, user, id), asymkey.ErrGPGKeyExternallyManaged)
	}

	_, err = db.GetEngine(ctx).ID(key.ID).Cols("verified").Update(&asymkey_model.GPGKey{Verified: true})
	require.NoError(t, err)
	managedEntity.Subkeys = nil
	require.NoError(t, managedEntity.AddSigningSubkey(config))
	require.NoError(t, managedEntity.AddUserId("Second UID", "", "user2@example.com", config))
	updated, newSubkeyID := armorKey(managedEntity), managedEntity.Subkeys[0].PublicKey.KeyIdString()
	require.NoError(t, asymkey.SynchronizeGPGKeys(ctx, user, sourceID, []string{updated}))
	otherUser := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	require.NoError(t, asymkey.SynchronizeGPGKeys(ctx, otherUser, sourceID, []string{managed}))
	unittest.AssertCount(t, &asymkey_model.GPGKey{KeyID: managedID}, 1)
	key = unittest.AssertExistsAndLoadBean(t, &asymkey_model.GPGKey{KeyID: managedID, OwnerID: ownerID})
	assert.True(t, key.Verified)
	unittest.AssertExistsAndLoadBean(t, &asymkey_model.GPGKey{KeyID: newSubkeyID, PrimaryKeyID: managedID})
	unittest.AssertNotExistsBean(t, &asymkey_model.GPGKey{KeyID: subkeyID})
	exported, err := asymkey_model.GPGKeyToEntity(ctx, key)
	require.NoError(t, err)
	assert.Len(t, exported.Identities, 2)
	require.NoError(t, asymkey.SynchronizeGPGKeys(ctx, user, sourceID, []string{updated}))

	require.NoError(t, asymkey.SynchronizeGPGKeys(ctx, user, sourceID, nil))
	var events []audit_model.Event
	require.NoError(t, db.GetEngine(ctx).Where("actor_id=? AND scope_id=?", user_model.AuthSourceUserID, ownerID).Asc("id").Find(&events))
	var actions []audit_model.Action
	for _, event := range events {
		if audit_model.DecodeMetadata(event.Metadata)["gpg_key_id"] == managedID {
			actions = append(actions, event.Action)
		}
	}
	assert.Equal(t, []audit_model.Action{audit_model.UserKeyGPGAdd, audit_model.UserKeyGPGRemove, audit_model.UserKeyGPGAdd, audit_model.UserKeyGPGRemove}, actions)
	for _, keyID := range []string{managedID, newSubkeyID} {
		unittest.AssertNotExistsBean(t, &asymkey_model.GPGKey{KeyID: keyID})
	}
	_, err = asymkey_model.GetGPGImportByKeyID(ctx, managedID)
	assert.True(t, asymkey_model.IsErrGPGKeyImportNotExist(err))
	for _, keyID := range []string{manualID, otherID} {
		unittest.AssertCount(t, &asymkey_model.GPGKey{KeyID: keyID}, 1)
	}
}
