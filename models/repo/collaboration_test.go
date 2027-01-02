// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo_test

import (
	"testing"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepository_GetCollaborators(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	t.Run("Repository_GetCollaborators", func(t *testing.T) {
		for _, repoID := range []int64{1, 2, 3, 4} {
			repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: repoID})
			collaborators, _, err := repo_model.GetCollaborators(t.Context(), &repo_model.FindCollaborationOptions{RepoID: repo.ID})
			assert.NoError(t, err)
			expectedLen, err := db.GetEngine(t.Context()).Count(&repo_model.Collaboration{RepoID: repoID})
			assert.NoError(t, err)
			assert.Len(t, collaborators, int(expectedLen))
			for _, collaborator := range collaborators {
				assert.Equal(t, collaborator.User.ID, collaborator.Collaboration.UserID)
				assert.Equal(t, repoID, collaborator.Collaboration.RepoID)
			}
		}

		// Test db.ListOptions
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 22})

		collaborators1, _, err := repo_model.GetCollaborators(t.Context(), &repo_model.FindCollaborationOptions{
			ListOptions: db.ListOptions{PageSize: 1, Page: 1},
			RepoID:      repo.ID,
		})
		assert.NoError(t, err)
		assert.Len(t, collaborators1, 1)

		collaborators2, _, err := repo_model.GetCollaborators(t.Context(), &repo_model.FindCollaborationOptions{
			ListOptions: db.ListOptions{PageSize: 1, Page: 2},
			RepoID:      repo.ID,
		})
		assert.NoError(t, err)
		assert.Len(t, collaborators2, 1)

		assert.NotEqual(t, collaborators1[0].ID, collaborators2[0].ID)
	})

	t.Run("Repository_IsCollaborator", func(t *testing.T) {
		test := func(repoID, userID int64, expected bool) {
			repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: repoID})
			actual, err := repo_model.IsCollaborator(t.Context(), repo.ID, userID)
			assert.NoError(t, err)
			assert.Equal(t, expected, actual)
		}
		test(3, 2, true)
		test(3, unittest.NonexistentID, false)
		test(4, 2, false)
		test(4, 4, true)
	})

	t.Run("Repository_IsOwnerMemberCollaborator", func(t *testing.T) {
		repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})

		// Organisation owner.
		actual, err := repo_model.HasAccessToRepoCodeUnit(t.Context(), repo1, 2)
		assert.NoError(t, err)
		assert.True(t, actual)

		// Team member.
		actual, err = repo_model.HasAccessToRepoCodeUnit(t.Context(), repo1, 4)
		assert.NoError(t, err)
		assert.True(t, actual)

		// Normal user.
		actual, err = repo_model.HasAccessToRepoCodeUnit(t.Context(), repo1, 1)
		assert.NoError(t, err)
		assert.False(t, actual)

		repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 4})

		// Collaborator.
		actual, err = repo_model.HasAccessToRepoCodeUnit(t.Context(), repo2, 4)
		assert.NoError(t, err)
		assert.True(t, actual)

		repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 15})

		// Repository owner.
		actual, err = repo_model.HasAccessToRepoCodeUnit(t.Context(), repo3, 2)
		assert.NoError(t, err)
		assert.True(t, actual)
	})

	t.Run("Repo_GetCollaboration", func(t *testing.T) {
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 4})

		// Existing collaboration.
		collab, err := repo_model.GetCollaboration(t.Context(), repo.ID, 4)
		assert.NoError(t, err)
		assert.NotNil(t, collab)
		assert.EqualValues(t, 4, collab.UserID)
		assert.EqualValues(t, 4, collab.RepoID)

		// Non-existing collaboration.
		collab, err = repo_model.GetCollaboration(t.Context(), repo.ID, 1)
		assert.NoError(t, err)
		assert.Nil(t, collab)
	})
}

func TestRepository_FindRepoCollaborators(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	assertCollaborators := func(t *testing.T, opts *repo_model.FindRepoCollaboratorsOptions, want []int64) {
		t.Helper()
		users, total, err := repo_model.FindRepoCollaborators(t.Context(), opts)
		require.NoError(t, err)
		assert.EqualValues(t, len(want), total)
		got := make([]int64, 0, len(users))
		for _, u := range users {
			got = append(got, u.ID)
		}
		assert.Equal(t, want, got)
	}

	t.Run("OrgRepoAffiliationsAndDedup", func(t *testing.T) {
		repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
		assertCollaborators(t, &repo_model.FindRepoCollaboratorsOptions{Repo: repo3, Affiliation: repo_model.CollaboratorAffiliationAll}, []int64{2, 4})
		assertCollaborators(t, &repo_model.FindRepoCollaboratorsOptions{Repo: repo3, Affiliation: repo_model.CollaboratorAffiliationDirect}, []int64{2})
		assertCollaborators(t, &repo_model.FindRepoCollaboratorsOptions{Repo: repo3, Affiliation: repo_model.CollaboratorAffiliationOutside}, []int64{})

		repo32 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32})
		assertCollaborators(t, &repo_model.FindRepoCollaboratorsOptions{Repo: repo32}, []int64{2, 10, 15})
		assertCollaborators(t, &repo_model.FindRepoCollaboratorsOptions{Repo: repo32, Affiliation: repo_model.CollaboratorAffiliationOutside}, []int64{10})
	})

	t.Run("OwnersTeamWithoutTeamRepoRow", func(t *testing.T) {
		repo := &repo_model.Repository{OwnerID: 6, OwnerName: "org6", Name: "no-team-repo", LowerName: "no-team-repo"}
		require.NoError(t, db.Insert(t.Context(), repo))
		assertCollaborators(t, &repo_model.FindRepoCollaboratorsOptions{Repo: repo}, []int64{5})
		isCollab, err := repo_model.IsEffectiveCollaborator(t.Context(), repo, 5)
		require.NoError(t, err)
		assert.True(t, isCollab)
	})

	t.Run("UnitSpecificTeamAndZeroAccessTeam", func(t *testing.T) {
		repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
		teamWithUnit := &organization.Team{OrgID: 3, Name: "unit-read", LowerName: "unit-read", AccessMode: perm.AccessModeNone}
		require.NoError(t, db.Insert(t.Context(), teamWithUnit))
		require.NoError(t, db.Insert(t.Context(), &organization.TeamRepo{OrgID: 3, TeamID: teamWithUnit.ID, RepoID: repo3.ID}))
		require.NoError(t, db.Insert(t.Context(), &organization.TeamUnit{OrgID: 3, TeamID: teamWithUnit.ID, Type: unit.TypeIssues, AccessMode: perm.AccessModeRead}))
		require.NoError(t, db.Insert(t.Context(), &organization.TeamUser{OrgID: 3, TeamID: teamWithUnit.ID, UID: 29}))

		teamNoUnit := &organization.Team{OrgID: 3, Name: "unit-none", LowerName: "unit-none", AccessMode: perm.AccessModeNone}
		require.NoError(t, db.Insert(t.Context(), teamNoUnit))
		require.NoError(t, db.Insert(t.Context(), &organization.TeamRepo{OrgID: 3, TeamID: teamNoUnit.ID, RepoID: repo3.ID}))
		require.NoError(t, db.Insert(t.Context(), &organization.TeamUser{OrgID: 3, TeamID: teamNoUnit.ID, UID: 5}))

		isCollab, err := repo_model.IsEffectiveCollaborator(t.Context(), repo3, 29)
		require.NoError(t, err)
		assert.True(t, isCollab)
		isCollab, err = repo_model.IsEffectiveCollaborator(t.Context(), repo3, 5)
		require.NoError(t, err)
		assert.False(t, isCollab)
	})

	t.Run("UserOwnedRepoOutsideReturnsEmpty", func(t *testing.T) {
		repo4 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 4})
		assertCollaborators(t, &repo_model.FindRepoCollaboratorsOptions{Repo: repo4, Affiliation: repo_model.CollaboratorAffiliationOutside}, []int64{})
	})
}
