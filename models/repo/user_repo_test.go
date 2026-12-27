// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo_test

import (
	"slices"
	"testing"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	perm_model "gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUserRepo(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	t.Run("GetIssuePostersWithSearch", testUserRepoGetIssuePostersWithSearch)
	t.Run("Assignees", testUserRepoAssignees)
	t.Run("AssigneesByUnit", testRepoAssigneesByUnit)
}

func testUserRepoAssignees(t *testing.T) {
	repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	users, err := repo_model.GetRepoAssignees(t.Context(), repo2, unit.TypeIssues)
	assert.NoError(t, err)
	assert.Len(t, users, 1)
	assert.Equal(t, int64(2), users[0].ID)

	repo21 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 21})
	users, err = repo_model.GetRepoAssignees(t.Context(), repo21, unit.TypeIssues)
	assert.NoError(t, err)
	if assert.Len(t, users, 4) {
		assert.ElementsMatch(t, []int64{10, 15, 16, 18}, []int64{users[0].ID, users[1].ID, users[2].ID, users[3].ID})
	}

	// do not return deactivated users
	assert.NoError(t, user_model.UpdateUserCols(t.Context(), &user_model.User{ID: 15, IsActive: false}, "is_active"))
	users, err = repo_model.GetRepoAssignees(t.Context(), repo21, unit.TypeIssues)
	assert.NoError(t, err)
	if assert.Len(t, users, 3) {
		assert.NotContains(t, []int64{users[0].ID, users[1].ID, users[2].ID}, 15)
	}
}

func testRepoAssigneesByUnit(t *testing.T) {
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	require.NoError(t, db.DeleteBeans(ctx, &organization.TeamRepo{RepoID: repo.ID}, &access_model.Access{RepoID: repo.ID}, &repo_model.Collaboration{RepoID: repo.ID}))

	const teamAdminID, issueReaderID, collaboratorID = 4, 5, 10
	addTeamMember := func(name string, userID int64, teamMode perm_model.AccessMode, unitType unit.Type, unitMode perm_model.AccessMode) {
		team := &organization.Team{OrgID: repo.OwnerID, LowerName: name, AccessMode: teamMode}
		require.NoError(t, db.Insert(ctx, team))
		require.NoError(t, db.Insert(ctx, &organization.TeamUser{OrgID: repo.OwnerID, TeamID: team.ID, UID: userID}))
		require.NoError(t, db.Insert(ctx, &organization.TeamUnit{OrgID: repo.OwnerID, TeamID: team.ID, Type: unitType, AccessMode: unitMode}))
		require.NoError(t, organization.AddTeamRepo(ctx, repo.OwnerID, team.ID, repo.ID))
	}
	addTeamMember("admins", teamAdminID, perm_model.AccessModeAdmin, unit.TypePullRequests, perm_model.AccessModeNone)
	addTeamMember("issue-readers", issueReaderID, perm_model.AccessModeNone, unit.TypeIssues, perm_model.AccessModeRead)
	require.NoError(t, db.Insert(ctx, &repo_model.Collaboration{RepoID: repo.ID, UserID: collaboratorID, Mode: perm_model.AccessModeRead}))
	require.NoError(t, db.Insert(ctx, &access_model.Access{RepoID: repo.ID, UserID: collaboratorID, Mode: perm_model.AccessModeRead}))

	candidates, err := user_model.GetUsersByIDs(ctx, []int64{teamAdminID, issueReaderID, collaboratorID})
	require.NoError(t, err)
	for unitType, expected := range map[unit.Type][]int64{
		unit.TypeIssues:       {teamAdminID, issueReaderID, collaboratorID},
		unit.TypePullRequests: {teamAdminID, collaboratorID},
	} {
		users, err := repo_model.GetRepoAssignees(ctx, repo, unitType)
		require.NoError(t, err)
		assert.ElementsMatch(t, expected, user_model.UserList(users).GetUserIDs())
		for _, candidate := range candidates {
			canBeAssigned, err := access_model.CanBeAssigned(ctx, candidate, repo, unitType)
			require.NoError(t, err)
			assert.Equal(t, slices.Contains(expected, candidate.ID), canBeAssigned, "%s %s", unitType.LogString(), candidate.Name)
		}
	}
}

func testUserRepoGetIssuePostersWithSearch(t *testing.T) {
	repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})

	users, err := repo_model.GetIssuePostersWithSearch(t.Context(), repo2, false, "USER")
	require.NoError(t, err)
	require.Len(t, users, 1)
	assert.Equal(t, "user2", users[0].Name)

	users, err = repo_model.GetIssuePostersWithSearch(t.Context(), repo2, false, "TW%O")
	require.NoError(t, err)
	require.Len(t, users, 1)
	assert.Equal(t, "user2", users[0].Name)
}

func TestStarredWatchedReposExcludeNonPublicOwners(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	const viewerID = 2
	// repo1: public repo under a public owner; repo38: public repo under a limited org (not publicly reachable)
	const publicOwnerRepo, limitedOwnerRepo = 1, 38

	require.NoError(t, db.Insert(t.Context(), &repo_model.Star{UID: viewerID, RepoID: publicOwnerRepo}))
	require.NoError(t, db.Insert(t.Context(), &repo_model.Star{UID: viewerID, RepoID: limitedOwnerRepo}))
	require.NoError(t, db.Insert(t.Context(), &repo_model.Watch{UserID: viewerID, RepoID: publicOwnerRepo, Mode: repo_model.WatchModeNormal}))
	require.NoError(t, db.Insert(t.Context(), &repo_model.Watch{UserID: viewerID, RepoID: limitedOwnerRepo, Mode: repo_model.WatchModeNormal}))

	listOpts := db.ListOptions{Page: 1, PageSize: 50}

	starred, _, err := repo_model.GetStarredRepos(t.Context(), &repo_model.StarredReposOptions{
		ListOptions: listOpts, StarrerID: viewerID, IncludePrivate: false,
	})
	require.NoError(t, err)
	assert.NotContains(t, repoIDs(starred), int64(limitedOwnerRepo), "a public repo under a limited owner must be hidden from a public star listing")
	assert.Contains(t, repoIDs(starred), int64(publicOwnerRepo), "a public repo under a public owner stays visible")

	watched, _, err := repo_model.GetWatchedRepos(t.Context(), &repo_model.WatchedReposOptions{
		ListOptions: listOpts, WatcherID: viewerID, IncludePrivate: false,
	})
	require.NoError(t, err)
	assert.NotContains(t, repoIDs(watched), int64(limitedOwnerRepo), "a public repo under a limited owner must be hidden from a public watch listing")
	assert.Contains(t, repoIDs(watched), int64(publicOwnerRepo), "a public repo under a public owner stays visible")
}

func repoIDs(repos []*repo_model.Repository) []int64 {
	ids := make([]int64, len(repos))
	for i, r := range repos {
		ids[i] = r.ID
	}
	return ids
}
