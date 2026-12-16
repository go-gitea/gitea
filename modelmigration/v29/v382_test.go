// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"strings"
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDisableSigningForUnflaggedGPGSubkeys(t *testing.T) {
	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(gpgKeyImportV382), new(gpgKeyV382))
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}

	config := &packet.Config{Algorithm: packet.PubKeyAlgoEdDSA}
	entity, err := openpgp.NewEntity("user", "", "user@example.com", config)
	require.NoError(t, err)
	require.NoError(t, entity.AddSigningSubkey(config))
	var armored strings.Builder
	writer, err := armor.Encode(&armored, openpgp.PublicKeyType, nil)
	require.NoError(t, err)
	require.NoError(t, entity.Serialize(writer))
	require.NoError(t, writer.Close())
	primaryKeyID := entity.PrimaryKey.KeyIdString()
	_, err = x.Insert(&gpgKeyImportV382{KeyID: primaryKeyID, Content: armored.String()}, []*gpgKeyV382{
		{KeyID: primaryKeyID, CanSign: true},
		{KeyID: entity.Subkeys[0].PublicKey.KeyIdString(), PrimaryKeyID: primaryKeyID, CanSign: true},
		{KeyID: entity.Subkeys[1].PublicKey.KeyIdString(), PrimaryKeyID: primaryKeyID, CanSign: true},
	})
	require.NoError(t, err)

	require.NoError(t, DisableSigningForUnflaggedGPGSubkeys(t.Context(), x))
	var canSign []bool
	require.NoError(t, x.Table("gpg_key").Cols("can_sign").Asc("id").Find(&canSign))
	assert.Equal(t, []bool{true, false, true}, canSign)
}
