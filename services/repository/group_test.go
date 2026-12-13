// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"testing"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/util"
	"gitea.dev/services/namespace"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMoveRepositoryToGroup(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	repo21 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32}) // public
	repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})   // private

	require.NoError(t, MoveRepositoryToGroup(t.Context(), repo21, 2))
	repo21 = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32})
	assert.Equal(t, "platform/Backend", repo21.GroupPath)
	assert.Equal(t, "/org3/platform/Backend/repo21", repo21.Link())

	assert.ErrorIs(t, MoveRepositoryToGroup(t.Context(), repo21, 3), namespace.ErrPrivateGroup)
	assert.True(t, organization.IsErrGroupNotExist(MoveRepositoryToGroup(t.Context(), repo21, 99)))
	require.NoError(t, MoveRepositoryToGroup(t.Context(), repo3, 3))

	stale := *repo3
	stale.GroupID, stale.GroupPath = 0, ""
	stale.Description = "edited"
	require.NoError(t, UpdateRepository(t.Context(), &stale, false))
	assert.EqualValues(t, 3, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3}).GroupID, "a stale snapshot must not revert the move")

	require.NoError(t, MoveRepositoryToGroup(t.Context(), repo21, 0))
	repo21 = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32})
	assert.Zero(t, repo21.GroupID)
	assert.Empty(t, repo21.GroupPath)

	stalePublic := *repo21 // loaded while public, saved after another request made it private and moved it into a private group
	require.NoError(t, MakeRepoPrivate(t.Context(), repo21, true))
	require.NoError(t, MoveRepositoryToGroup(t.Context(), repo21, 3))
	stalePublic.Description = "edited"
	assert.ErrorIs(t, UpdateRepository(t.Context(), &stalePublic, false), namespace.ErrPrivateGroup)
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32}).IsPrivate)

	repo3 = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	staleName := *repo3 // loaded before the rename below
	require.NoError(t, ChangeRepositoryName(t.Context(), unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}), repo3, "repo3-renamed"))
	staleName.Description = "edited again"
	require.NoError(t, UpdateRepository(t.Context(), &staleName, false))
	assert.Equal(t, "repo3-renamed", unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3}).Name, "a stale snapshot must not revert the rename")
	require.NoError(t, ChangeRepositoryName(t.Context(), unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}), repo3, "repo3")) // the git directories are shared by the package's tests

	user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	perm4, err := access_model.GetDoerRepoPermission(t.Context(), repo21, user4)
	require.NoError(t, err)
	assert.ErrorIs(t, MoveRepositoryToGroupAs(t.Context(), user4, &perm4, repo21, 0), util.ErrPermissionDenied, "the permission is checked under the lock")
}

func TestPrivateGroupInvariant(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	require.NoError(t, MoveRepositoryToGroup(t.Context(), repo3, 3))

	assert.ErrorIs(t, MakeRepoPrivate(t.Context(), repo3, false), namespace.ErrPrivateGroup)
	repo3.IsPrivate = false
	assert.ErrorIs(t, UpdateRepository(t.Context(), repo3, true), namespace.ErrPrivateGroup, "API PATCH and web edits use UpdateRepository")
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3}).IsPrivate)
	repo3.IsPrivate = true

	err := UpdateRepoUnitsPublicAccess(t.Context(), repo3, []*repo_model.RepoUnit{{Type: unit.TypeCode, AnonymousAccessMode: perm.AccessModeRead}})
	assert.ErrorIs(t, err, namespace.ErrPrivateGroup)
	require.NoError(t, UpdateRepoUnitsPublicAccess(t.Context(), repo3, []*repo_model.RepoUnit{{Type: unit.TypeCode}}))

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	org3 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3})
	_, err = CreateRepositoryDirectly(t.Context(), doer, org3, CreateRepoOptions{Name: "pub-in-secret", GroupID: 3}, true)
	assert.ErrorIs(t, err, namespace.ErrPrivateGroup)
	created, err := CreateRepositoryDirectly(t.Context(), doer, org3, CreateRepoOptions{Name: "priv-in-secret", GroupID: 3, IsPrivate: true}, true)
	require.NoError(t, err)
	assert.Equal(t, "secret", created.GroupPath)
	_, err = CreateRepositoryDirectly(t.Context(), doer, org3, CreateRepoOptions{Name: "mirror", GroupID: 1, IsMirror: true}, true)
	assert.ErrorIs(t, err, ErrRepoGroupUnsupported)
}

func TestForkInPrivateGroupStaysPrivate(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	base := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2}) // user2/repo2, private
	fork := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5}) // org3/repo5, private
	fork.IsFork, fork.ForkID = true, base.ID
	require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(t.Context(), fork, "is_fork", "fork_id"))
	require.NoError(t, MoveRepositoryToGroup(t.Context(), fork, 3))

	require.NoError(t, MakeRepoPrivate(t.Context(), base, false))
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5}).IsPrivate)

	require.NoError(t, MakeRepoPrivate(t.Context(), base, true))
	base.IsPrivate = false
	require.NoError(t, UpdateRepository(t.Context(), base, true))
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5}).IsPrivate)
}

func TestTransferClearsGroup(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	require.NoError(t, MoveRepositoryToGroup(t.Context(), repo3, 1))
	require.NoError(t, repo3.LoadOwner(t.Context()))
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	require.NoError(t, AcceptTransferOwnership(t.Context(), repo3, doer)) // repo_transfer.yml id=1 moves repo3 to user1

	transferred := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	assert.EqualValues(t, 1, transferred.OwnerID)
	assert.Zero(t, transferred.GroupID)
	assert.Empty(t, transferred.GroupPath)
}

func TestCanDoerMoveRepositoryToGroup(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	check := func(uid, groupID int64) bool {
		doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: uid})
		p, err := access_model.GetIndividualUserRepoPermission(t.Context(), repo3, doer)
		require.NoError(t, err)
		ok, err := CanDoerMoveRepositoryToGroup(t.Context(), doer, repo3, &p, groupID)
		require.NoError(t, err)
		return ok
	}
	assert.True(t, check(2, 1), "org owner")
	assert.False(t, check(4, 1), "member without admin access to the repo")

	// user28 creates repos through team12Creators (admin, specific repos); the team does not cover groups
	require.NoError(t, AddOrUpdateCollaborator(t.Context(), repo3, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28}), perm.AccessModeAdmin))
	assert.False(t, check(28, 1), "repo admins cannot change team access by default")
	org3 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3})
	org3.RepoAdminChangeTeamAccess = true
	require.NoError(t, user_model.UpdateUserCols(t.Context(), org3, "repo_admin_change_team_access"))
	repo3.Owner = nil
	assert.True(t, check(28, 0), "a team that can create repos covers the top level")
	assert.False(t, check(28, 1), "a specific-repos team does not cover groups")
	_, err := db.GetEngine(t.Context()).ID(12).Cols("includes_all_repositories").Update(&organization.Team{IncludesAllRepositories: true})
	require.NoError(t, err)
	assert.True(t, check(28, 1), "an all-repos team that can create repos covers every group")
}
