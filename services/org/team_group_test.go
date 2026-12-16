// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	repo_service "gitea.dev/services/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func canRead(t *testing.T, uid, repoID int64) bool {
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: repoID})
	p, err := access_model.GetIndividualUserRepoPermission(t.Context(), repo, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: uid}))
	require.NoError(t, err)
	return p.CanRead(unit.TypeCode)
}

func teamRepoIDs(t *testing.T, teamID int64) []int64 {
	var ids []int64
	require.NoError(t, db.GetEngine(t.Context()).Table("team_repo").Where("team_id = ?", teamID).Cols("repo_id").Find(&ids))
	return ids
}

func TestTeamGroupScope(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	team := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2}) // org3 "team1", user4 is a member, has repo3
	repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	repo5 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5})
	require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), repo5, 2)) // platform/Backend

	require.NoError(t, SetTeamGroupScope(t.Context(), team, []int64{1}))
	assert.ElementsMatch(t, []int64{5}, teamRepoIDs(t, team.ID), "subgroups are covered, repositories outside lose the team")
	assert.Equal(t, 1, unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2}).NumRepos)
	assert.True(t, canRead(t, 4, 5))
	assert.False(t, canRead(t, 4, 3))

	assert.ErrorIs(t, repo_service.TeamAddRepository(t.Context(), team, repo3), repo_service.ErrTeamGroupScoped)
	assert.ErrorIs(t, repo_service.RemoveRepositoryFromTeam(t.Context(), team, 5), repo_service.ErrTeamGroupScoped)
	assert.ErrorIs(t, repo_service.AddAllRepositoriesToTeam(t.Context(), team), repo_service.ErrTeamGroupScoped)
	assert.ErrorIs(t, repo_service.RemoveSpecifiedRepositoriesFromTeam(t.Context(), team), repo_service.ErrTeamGroupScoped)

	t.Run("FutureRepositories", func(t *testing.T) {
		doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		created, err := repo_service.CreateRepositoryDirectly(t.Context(), doer, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3}),
			repo_service.CreateRepoOptions{Name: "scoped-new", GroupID: 2, IsPrivate: true}, true)
		require.NoError(t, err)
		assert.Contains(t, teamRepoIDs(t, team.ID), created.ID)
		assert.True(t, canRead(t, 4, created.ID))

		require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), created, 0))
		assert.NotContains(t, teamRepoIDs(t, team.ID), created.ID)
		assert.False(t, canRead(t, 4, created.ID))
	})

	t.Run("OverlapAndGroupMove", func(t *testing.T) {
		require.NoError(t, SetTeamGroupScope(t.Context(), team, []int64{1, 2}))
		assert.ElementsMatch(t, []int64{5}, teamRepoIDs(t, team.ID))
		backend := unittest.AssertExistsAndLoadBean(t, &organization.Group{ID: 2})
		require.NoError(t, MoveGroup(t.Context(), backend, 0))
		assert.ElementsMatch(t, []int64{5}, teamRepoIDs(t, team.ID), "Backend is assigned itself")

		require.NoError(t, SetTeamGroupScope(t.Context(), team, []int64{1}))
		assert.Empty(t, teamRepoIDs(t, team.ID), "Backend moved out of platform")
		require.NoError(t, MoveGroup(t.Context(), backend, 1))
		assert.ElementsMatch(t, []int64{5}, teamRepoIDs(t, team.ID), "moving a group into a scope grants access")
	})

	t.Run("OtherGrants", func(t *testing.T) {
		require.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), repo5, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4}), perm.AccessModeRead))
		other := &organization.Team{OrgID: 3, Name: "all-repos", AccessMode: perm.AccessModeRead, IncludesAllRepositories: true}
		require.NoError(t, NewTeam(t.Context(), other))
		require.NoError(t, AddTeamMember(t.Context(), other, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})))
		require.NoError(t, AddTeamMember(t.Context(), team, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})))

		require.NoError(t, SetTeamGroupScope(t.Context(), team, nil))
		assert.Empty(t, teamRepoIDs(t, team.ID), "an empty scope covers no repositories")
		assert.True(t, canRead(t, 4, 5), "the collaborator keeps access")
		assert.True(t, canRead(t, 5, 5), "another team keeps granting access")
	})

	t.Run("ClearAndDelete", func(t *testing.T) {
		require.NoError(t, SetTeamGroupScope(t.Context(), team, []int64{1}))
		require.NoError(t, ClearTeamGroupScope(t.Context(), team))
		assert.ElementsMatch(t, []int64{5}, teamRepoIDs(t, team.ID), "a cleared scope keeps the repositories as specific ones")
		require.NoError(t, repo_service.TeamAddRepository(t.Context(), team, repo3))

		require.NoError(t, SetTeamGroupScope(t.Context(), team, []int64{1}))
		require.NoError(t, DeleteTeam(t.Context(), team))
		unittest.AssertNotExistsBean(t, &organization.TeamGroup{TeamID: team.ID})
	})

	owners := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 1})
	assert.Error(t, SetTeamGroupScope(t.Context(), owners, []int64{1}), "the owners team stays all-repos")
	foreign := &organization.Team{ID: 3, OrgID: 6}
	assert.True(t, organization.IsErrGroupNotExist(SetTeamGroupScope(t.Context(), foreign, []int64{1})))
}

func TestGroupScopedTeamsKeepWatchesOnMove(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	repo5 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5}) // private
	require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), repo5, 1))
	oldTeam := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2}) // user4 is a member
	require.NoError(t, SetTeamGroupScope(t.Context(), oldTeam, []int64{1}))
	newTeam := &organization.Team{OrgID: 3, Name: "secret-team", AccessMode: perm.AccessModeRead, Units: []*organization.TeamUnit{{OrgID: 3, Type: unit.TypeCode, AccessMode: perm.AccessModeRead}}}
	require.NoError(t, NewTeam(t.Context(), newTeam))
	require.NoError(t, AddTeamMember(t.Context(), newTeam, user4))
	require.NoError(t, SetTeamGroupScope(t.Context(), newTeam, []int64{3}))
	require.NoError(t, repo_model.WatchRepoAuto(t.Context(), user4, repo5, true))

	require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), repo5, 3)) // from the old team's group to the new team's
	assert.ElementsMatch(t, []int64{5}, teamRepoIDs(t, newTeam.ID))
	assert.True(t, repo_model.IsWatchingRepo(t.Context(), user4.ID, repo5.ID), "a member of both teams keeps watching")
}

func TestGroupScopedCreator(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	creators := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 12}) // team12Creators, admin, can create, user28
	require.NoError(t, SetTeamGroupScope(t.Context(), creators, []int64{1}))

	can := func(groupID int64) bool {
		ok, err := organization.CanCreateRepoInGroup(t.Context(), 3, groupID, 28)
		require.NoError(t, err)
		return ok
	}
	assert.True(t, can(1))
	assert.True(t, can(2), "subgroups are covered")
	assert.False(t, can(3))
	assert.False(t, can(0), "a group-scoped team cannot create at the top level")
	anywhere, err := organization.CanCreateOrgRepoAnywhere(t.Context(), 3, 28)
	require.NoError(t, err)
	assert.True(t, anywhere)
	_, err = db.GetEngine(t.Context()).ID(creators.ID).Cols("can_create_org_repo").Update(&organization.Team{CanCreateOrgRepo: false})
	require.NoError(t, err)
	anywhere, err = organization.CanCreateOrgRepoAnywhere(t.Context(), 3, 28)
	require.NoError(t, err)
	assert.True(t, anywhere && can(1), "an admin team creates in the groups it covers without the creation flag, wherever it is asked")
	orgs, err := organization.GetOrgsCanCreateRepoByUserID(t.Context(), 28)
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(orgs, func(o *organization.Organization) bool { return o.ID == 3 }), "the owner picker lists it too")
	_, err = db.GetEngine(t.Context()).ID(creators.ID).Cols("can_create_org_repo").Update(&organization.Team{CanCreateOrgRepo: true})
	require.NoError(t, err)
	manage, err := organization.CanManageGroup(t.Context(), 3, 2, 28)
	require.NoError(t, err)
	assert.True(t, manage, "an admin team manages the groups it covers")

	tree, err := organization.LoadGroupTree(t.Context(), 3)
	require.NoError(t, err)
	for _, uid := range []int64{2, 4, 28} { // owner, member of a read team, group-scoped admin creator
		coverage, err := organization.LoadGroupCoverage(t.Context(), 3, uid, tree)
		require.NoError(t, err)
		for _, g := range tree.Groups() {
			create, err := organization.CanCreateRepoInGroup(t.Context(), 3, g.ID, uid)
			require.NoError(t, err)
			manage, err := organization.CanManageGroup(t.Context(), 3, g.ID, uid)
			require.NoError(t, err)
			assert.Equal(t, create, coverage.CanCreateRepoIn(g.ID), "create: user %d, group %d", uid, g.ID)
			assert.Equal(t, manage, coverage.CanManage(g.ID), "manage: user %d, group %d", uid, g.ID)
		}
	}

	user28 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28})
	created, err := repo_service.CreateRepositoryDirectly(t.Context(), user28, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3}),
		repo_service.CreateRepoOptions{Name: "by-creator", GroupID: 1}, true)
	require.NoError(t, err)
	assert.Contains(t, teamRepoIDs(t, creators.ID), created.ID, "the team gets the repository before the creator fallback")
	unittest.AssertNotExistsBean(t, &repo_model.Collaboration{RepoID: created.ID, UserID: 28}) // the admin team makes the creator fallback unnecessary

	org := unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3})
	visible, err := VisibleGroups(t.Context(), user28, org, tree)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{1, 2}, visible.Values())
}

func BenchmarkMoveGroupWithScopedTeam(b *testing.B) {
	require.NoError(b, unittest.PrepareTestDatabase())
	ctx := b.Context()
	org := unittest.AssertExistsAndLoadBean(b, &organization.Organization{ID: 3})
	team := unittest.AssertExistsAndLoadBean(b, &organization.Team{ID: 2})
	big, err := CreateGroup(ctx, org, CreateGroupOptions{Name: "big"})
	require.NoError(b, err)
	repos := make([]*repo_model.Repository, 0, 200)
	for i := range cap(repos) {
		name := fmt.Sprintf("bench-%d", i)
		repos = append(repos, &repo_model.Repository{OwnerID: 3, OwnerName: "org3", Name: name, LowerName: strings.ToLower(name), GroupID: big.ID, GroupPath: "big", IsPrivate: true})
	}
	require.NoError(b, db.Insert(ctx, repos))
	require.NoError(b, SetTeamGroupScope(ctx, team, []int64{1}))

	for b.Loop() {
		require.NoError(b, MoveGroup(ctx, big, 1)) // the team gains 200 repositories
		require.NoError(b, MoveGroup(ctx, big, 0)) // and loses them again
	}
}
