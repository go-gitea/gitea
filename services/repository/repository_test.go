// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"testing"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAttachLinkedTypeAndRepoID(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	testCases := []struct {
		name             string
		attachID         int64
		expectedUnitType unit.Type
		expectedRepoID   int64
	}{
		{"LinkedIssue", 1, unit.TypeIssues, 1},
		{"LinkedComment", 3, unit.TypePullRequests, 1},
		{"LinkedRelease", 9, unit.TypeReleases, 1},
		{"Notlinked", 10, unit.TypeInvalid, 0},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			attach, err := repo_model.GetAttachmentByID(t.Context(), tc.attachID)
			assert.NoError(t, err)
			unitType, repoID, err := GetAttachmentLinkedTypeAndRepoID(t.Context(), attach)
			assert.NoError(t, err)
			assert.Equal(t, tc.expectedUnitType, unitType)
			assert.Equal(t, tc.expectedRepoID, repoID)
		})
	}
}

func TestUpdateRepositoryVisibilityChanged(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	// Get sample repo and change visibility
	repo, err := repo_model.GetRepositoryByID(t.Context(), 9)
	assert.NoError(t, err)
	repo.IsPrivate = true

	// Update it
	err = updateRepository(t.Context(), repo, true)
	assert.NoError(t, err)

	// Check visibility of action has become private
	act := activities_model.Action{}
	_, err = db.GetEngine(t.Context()).ID(3).Get(&act)

	assert.NoError(t, err)
	assert.True(t, act.IsPrivate)
}

func TestRemoveLegacyDaemonExport(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	for _, tc := range []struct {
		repoID       int64 // public repo
		private      bool
		wantExported bool
	}{
		{repoID: 1, wantExported: true},
		{repoID: 1, private: true},
		{repoID: 38}, // limited owner
	} {
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: tc.repoID})
		repo.IsPrivate = tc.private
		marker, err := git.CreateRepoFile(t.Context(), repo, "git-daemon-export-ok")
		require.NoError(t, err)
		require.NoError(t, marker.Close())

		require.NoError(t, RemoveLegacyDaemonExport(t.Context(), repo))
		exported, err := git.IsRepoFileExist(t.Context(), repo, "git-daemon-export-ok")
		require.NoError(t, err)
		assert.Equal(t, tc.wantExported, exported)

		require.NoError(t, RemoveLegacyDaemonExport(t.Context(), repo)) // no marker is not an error
	}
}

func TestRepository_HasWiki(t *testing.T) {
	unittest.PrepareTestEnv(t)
	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	assert.True(t, HasWiki(t.Context(), repo1))

	repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	assert.False(t, HasWiki(t.Context(), repo2))
}

func TestMakeRepoPrivate(t *testing.T) {
	for _, name := range []string{"MakeRepoPrivate", "updateRepository"} {
		t.Run(name, func(t *testing.T) {
			assert.NoError(t, unittest.PrepareTestDatabase())

			repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
			assert.False(t, repo.IsPrivate)

			watchers, _, err := repo_model.GetRepoWatchers(t.Context(), repo.ID, nil, db.ListOptions{Page: 1})
			require.NoError(t, err)
			require.NotEmpty(t, watchers)

			marker, err := git.CreateRepoFile(t.Context(), repo, "git-daemon-export-ok")
			require.NoError(t, err)
			require.NoError(t, marker.Close())

			if name == "MakeRepoPrivate" {
				assert.NoError(t, MakeRepoPrivate(t.Context(), repo, true))
			} else {
				repo.IsPrivate = true
				require.NoError(t, updateRepository(t.Context(), repo, true))
			}

			watchers, _, err = repo_model.GetRepoWatchers(t.Context(), repo.ID, nil, db.ListOptions{Page: 1})
			assert.NoError(t, err)
			assert.Empty(t, watchers)

			exported, err := git.IsRepoFileExist(t.Context(), repo, "git-daemon-export-ok")
			assert.NoError(t, err)
			assert.False(t, exported)

			updatedRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: repo.ID})
			if name == "MakeRepoPrivate" {
				assert.True(t, updatedRepo.IsPrivate)
			}
			assert.Zero(t, updatedRepo.NumWatches)
		})
	}
}
