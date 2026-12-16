// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"testing"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/structs"
	repo_service "gitea.dev/services/repository"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVisibleGroups(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	org := unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3})
	tree, err := organization.LoadGroupTree(t.Context(), org.ID)
	require.NoError(t, err)
	visible := func(uid int64) []int64 {
		var doer *user_model.User
		if uid != 0 {
			doer = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: uid})
		}
		set, err := VisibleGroups(t.Context(), doer, org, tree)
		require.NoError(t, err)
		return set.Values()
	}

	assert.ElementsMatch(t, []int64{1, 2}, visible(0), "anonymous users see public chains")
	assert.ElementsMatch(t, []int64{1, 2, 3}, visible(2), "org owner")
	assert.ElementsMatch(t, []int64{1, 2, 3}, visible(1), "site admin")
	assert.ElementsMatch(t, []int64{1, 2}, visible(4), "member without a covering team")

	repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), repo3, 3))
	require.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), repo3, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5}), perm.AccessModeRead))
	assert.ElementsMatch(t, []int64{1, 2, 3}, visible(5), "a collaborator sees the group holding the repository")

	_, err = db.GetEngine(t.Context()).ID(2).Cols("includes_all_repositories").Update(&organization.Team{IncludesAllRepositories: true})
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{1, 2, 3}, visible(4), "a member of an all-repositories team")

	empty, err := CreateGroup(t.Context(), org, CreateGroupOptions{Name: "empty-secret", Visibility: structs.VisibleTypePrivate})
	require.NoError(t, err)
	tree, err = organization.LoadGroupTree(t.Context(), org.ID)
	require.NoError(t, err)
	assert.Contains(t, visible(4), empty.ID)
	_, err = db.GetEngine(t.Context()).ID(4).Cols("is_restricted").Update(&user_model.User{IsRestricted: true})
	require.NoError(t, err)
	assert.NotContains(t, visible(4), empty.ID, "a restricted user only sees the groups holding their repositories")
	assert.Contains(t, visible(4), int64(3), "repo3 in the private group is still accessible through the team")
	manage, err := CanDoerManageGroup(t.Context(), unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4}), org, 1)
	require.NoError(t, err)
	assert.False(t, manage)
}
