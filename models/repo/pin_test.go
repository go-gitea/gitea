// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo_test

import (
	"testing"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPinRepo(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	assertPinned := func(viewer *user_model.User, repoIDs ...int64) {
		t.Helper()
		repos, err := repo_model.GetPinnedRepos(t.Context(), user2.ID, viewer)
		require.NoError(t, err)
		assert.Equal(t, repoIDs, repos.IDs())
	}

	const inaccessibleRepoID = 41 // private repository of an organization user2 is not in
	require.NoError(t, db.Insert(t.Context(), &repo_model.RepositoryPin{OwnerID: user2.ID, RepoID: inaccessibleRepoID}))
	for _, repoID := range []int64{16, 1, 1, 38, 3, 2} { // 16, 3 and 2 are private, 38 belongs to a limited organization
		require.NoError(t, repo_model.PinRepo(t.Context(), user2, repoID))
	}
	unittest.AssertNotExistsBean(t, &repo_model.RepositoryPin{RepoID: inaccessibleRepoID})
	assertPinned(user2, 16, 1, 38, 3, 2)
	assertPinned(unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4}), 1, 38, 3) // user4 is in the organization of 3
	assertPinned(unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 10}), 1, 38)
	assertPinned(nil, 1)

	require.NoError(t, repo_model.PinRepo(t.Context(), user2, 4))
	assert.ErrorIs(t, repo_model.PinRepo(t.Context(), user2, 8), util.ErrInvalidArgument)
	require.NoError(t, repo_model.UnpinRepo(t.Context(), user2.ID, 1))
	require.NoError(t, repo_model.PinRepo(t.Context(), user2, 8))
	assertPinned(user2, 16, 38, 3, 2, 4, 8)

	require.NoError(t, repo_model.MovePinnedRepo(t.Context(), user2, 16, 4))
	assertPinned(user2, 38, 3, 2, 16, 4, 8)
	require.NoError(t, repo_model.MovePinnedRepo(t.Context(), user2, 8, 1))
	assertPinned(user2, 8, 38, 3, 2, 16, 4)
	assert.ErrorIs(t, repo_model.MovePinnedRepo(t.Context(), user2, 8, 0), util.ErrInvalidArgument)
	assert.ErrorIs(t, repo_model.MovePinnedRepo(t.Context(), user2, 8, 7), util.ErrInvalidArgument)
	assert.ErrorIs(t, repo_model.MovePinnedRepo(t.Context(), user2, 1, 1), util.ErrNotExist)
}
