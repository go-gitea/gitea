// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package deploykey

import (
	"testing"
	"time"

	"gitea.dev/models/db"
	"gitea.dev/models/perm"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeployToken(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	key, err := AddDeployKeyToken(t.Context(), 1, "ci", perm.AccessModeWrite, 0)
	require.NoError(t, err)
	assert.False(t, key.IsReadOnly())
	assert.Len(t, key.Token, len(DeployTokenPrefix)+deployTokenLength)

	got, err := VerifyDeployKeyToken(t.Context(), key.Token)
	require.NoError(t, err)
	assert.Equal(t, key.ID, got.ID)
	assert.Empty(t, got.Token, "the token itself is never stored")

	_, err = VerifyDeployKeyToken(t.Context(), "not-a-token")
	assert.True(t, IsErrDeployKeyNotExist(err))

	_, err = AddDeployKeyToken(t.Context(), 1, "ci", perm.AccessModeWrite, 0)
	assert.True(t, IsErrDeployKeyNameAlreadyUsed(err))

	regenerated, err := RegenerateDeployKeyToken(t.Context(), 1, key.ID, 0)
	require.NoError(t, err)
	assert.Equal(t, key.Name, regenerated.Name)
	assert.Equal(t, key.Mode, regenerated.Mode)
	assert.False(t, unittest.AssertExistsAndLoadBean(t, &DeployKey{ID: key.ID}).HasUsed(), "regenerating is not a use")

	_, err = VerifyDeployKeyToken(t.Context(), key.Token)
	assert.True(t, IsErrDeployKeyNotExist(err), "the old token stops working")
	_, err = VerifyDeployKeyToken(t.Context(), regenerated.Token)
	require.NoError(t, err)

	defer timeutil.MockSet(time.Unix(1000000, 0))()
	expiresUnix := timeutil.TimeStampNow() + 1
	expiring, err := AddDeployKeyToken(t.Context(), 1, "expiring", perm.AccessModeRead, expiresUnix)
	require.NoError(t, err)
	_, err = VerifyDeployKeyToken(t.Context(), expiring.Token)
	require.NoError(t, err)
	timeutil.MockSet(expiresUnix.AsTime())
	_, err = VerifyDeployKeyToken(t.Context(), expiring.Token)
	assert.True(t, IsErrDeployKeyNotExist(err))
	regenerated, err = RegenerateDeployKeyToken(t.Context(), 1, expiring.ID, expiresUnix+1)
	require.NoError(t, err)
	got, err = VerifyDeployKeyToken(t.Context(), regenerated.Token)
	require.NoError(t, err)
	assert.Equal(t, expiresUnix+1, got.ExpiresUnix)

	// an SSH deploy-key has no token to regenerate
	sshKey := &DeployKey{RepoID: 1, KeyType: KeyTypeSSH, Name: "ssh"}
	require.NoError(t, db.Insert(t.Context(), sshKey))
	_, err = RegenerateDeployKeyToken(t.Context(), 1, sshKey.ID, 0)
	assert.True(t, IsErrDeployKeyNotExist(err))
}
