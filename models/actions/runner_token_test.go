// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"testing"

	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetLatestRunnerToken(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	token := unittest.AssertExistsAndLoadBean(t, &ActionRunnerToken{ID: 3})
	expectedToken, err := GetLatestRunnerToken(t.Context(), 1, 0)
	assert.NoError(t, err)
	assert.Equal(t, expectedToken, token)
}

func TestNewRunnerToken(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	token, err := NewRunnerToken(t.Context(), 1, 0)
	assert.NoError(t, err)
	expectedToken, err := GetLatestRunnerToken(t.Context(), 1, 0)
	assert.NoError(t, err)
	assert.Equal(t, expectedToken, token)
}

func TestGetRunnerToken(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	token, err := NewRunnerToken(t.Context(), 1, 0)
	require.NoError(t, err)
	found, err := GetRunnerToken(t.Context(), token.Token)
	require.NoError(t, err)
	assert.Equal(t, token.ID, found.ID)

	// the plaintext column must not take part in the lookup
	_, err = db.GetEngine(t.Context()).ID(token.ID).Cols("token_hash").Update(&ActionRunnerToken{})
	require.NoError(t, err)
	_, err = GetRunnerToken(t.Context(), token.Token)
	assert.ErrorIs(t, err, util.ErrNotExist)
}

func TestRunnerGroupToken(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	group, err := CreateRunnerGroup(t.Context(), 1, "gpu")
	require.NoError(t, err)

	groupToken, err := GetOrCreateActiveRunnerGroupToken(t.Context(), group)
	require.NoError(t, err)
	assert.Equal(t, [3]int64{0, 0, group.ID}, [3]int64{groupToken.OwnerID, groupToken.RepoID, groupToken.GroupID})
	sameToken, err := GetOrCreateActiveRunnerGroupToken(t.Context(), group)
	require.NoError(t, err)
	assert.Equal(t, groupToken.ID, sameToken.ID)
	globalToken, err := GetOrCreateActiveRunnerToken(t.Context(), 0, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 1, globalToken.ID, "the group token is not the global token")

	_, err = NewRunnerToken(t.Context(), 0, 0)
	require.NoError(t, err)
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &ActionRunnerToken{ID: groupToken.ID}).IsActive, "resetting the global token keeps the group token")
	newGroupToken, err := NewRunnerGroupToken(t.Context(), group)
	require.NoError(t, err)
	assert.False(t, unittest.AssertExistsAndLoadBean(t, &ActionRunnerToken{ID: groupToken.ID}).IsActive)
	latestGlobalToken, err := GetLatestRunnerToken(t.Context(), 0, 0)
	require.NoError(t, err)
	assert.True(t, latestGlobalToken.IsActive, "resetting the group token keeps the global token")

	require.NoError(t, DeleteRunnerGroup(t.Context(), group))
	_, err = GetRunnerToken(t.Context(), newGroupToken.Token)
	assert.ErrorIs(t, err, util.ErrNotExist)

	build, err := CreateRunnerGroup(t.Context(), 1, "build")
	require.NoError(t, err)
	buildToken, err := NewRunnerGroupToken(t.Context(), build)
	require.NoError(t, err)
	require.NoError(t, DeleteRunnerGroupsByOwner(t.Context(), 1))
	_, err = GetRunnerToken(t.Context(), buildToken.Token)
	assert.ErrorIs(t, err, util.ErrNotExist)
}
