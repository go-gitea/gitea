// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"strconv"
	"testing"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanBlockUser(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	user1 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	user29 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 29})
	org3 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3})

	// Doer can't self block
	assert.False(t, CanBlockUser(t.Context(), user1, user2, user1))
	// Blocker can't be blockee
	assert.False(t, CanBlockUser(t.Context(), user1, user2, user2))
	// Can't block already blocked user
	assert.False(t, CanBlockUser(t.Context(), user1, user2, user29))
	// Blockee can't be an organization
	assert.False(t, CanBlockUser(t.Context(), user1, user2, org3))
	// Doer must be blocker or admin
	assert.False(t, CanBlockUser(t.Context(), user2, user4, user29))
	// Organization can't block a member
	assert.False(t, CanBlockUser(t.Context(), user1, org3, user4))
	// Doer must be organization owner or admin if blocker is an organization
	assert.False(t, CanBlockUser(t.Context(), user4, org3, user2))

	assert.True(t, CanBlockUser(t.Context(), user1, user2, user4))
	assert.True(t, CanBlockUser(t.Context(), user2, user2, user4))
	assert.True(t, CanBlockUser(t.Context(), user2, org3, user29))
}

func TestCanUnblockUser(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	user1 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	user28 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28})
	user29 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 29})
	org17 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 17})

	// Doer can't self unblock
	assert.False(t, CanUnblockUser(t.Context(), user1, user2, user1))
	// Can't unblock not blocked user
	assert.False(t, CanUnblockUser(t.Context(), user1, user2, user28))
	// Doer must be blocker or admin
	assert.False(t, CanUnblockUser(t.Context(), user28, user2, user29))
	// Doer must be organization owner or admin if blocker is an organization
	assert.False(t, CanUnblockUser(t.Context(), user2, org17, user28))

	assert.True(t, CanUnblockUser(t.Context(), user1, user2, user29))
	assert.True(t, CanUnblockUser(t.Context(), user2, user2, user29))
	assert.True(t, CanUnblockUser(t.Context(), user1, org17, user28))
	// Existing block can still be removed after the blockee becomes an admin.
	user29.IsAdmin = true
	assert.False(t, user_model.IsUserBlockedBy(t.Context(), user29, user2.ID))
	assert.True(t, CanUnblockUser(t.Context(), user2, user2, user29))
}

func TestBlockUserRemovesRelations(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Database.IterateBufferSize, 1)()

	blocker := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 33})
	blockee := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
	var repoIDs, issueIDs [2]int64
	for index := range repoIDs {
		repo := &repo_model.Repository{OwnerID: blocker.ID, LowerName: strconv.Itoa(index), IsPrivate: index == 0}
		require.NoError(t, db.Insert(t.Context(), repo))
		require.NoError(t, repo_model.StarRepo(t.Context(), blockee, repo, true))
		require.NoError(t, repo_model.WatchRepoAuto(t.Context(), blockee, repo, true))
		require.NoError(t, db.Insert(t.Context(), &repo_model.Collaboration{RepoID: repo.ID, UserID: blockee.ID, Mode: perm.AccessModeWrite}))
		issue := &issues_model.Issue{RepoID: repo.ID, Index: 1}
		require.NoError(t, db.Insert(t.Context(), issue))
		require.NoError(t, db.Insert(t.Context(), &issues_model.IssueAssignees{IssueID: issue.ID, AssigneeID: blockee.ID}))
		repoIDs[index], issueIDs[index] = repo.ID, issue.ID
	}

	require.NoError(t, BlockUser(t.Context(), blocker, blocker, blockee, ""))
	for index := range repoIDs {
		unittest.AssertNotExistsBean(t, &repo_model.Star{UID: blockee.ID, RepoID: repoIDs[index]})
		unittest.AssertNotExistsBean(t, &repo_model.Watch{UserID: blockee.ID, RepoID: repoIDs[index]})
		unittest.AssertNotExistsBean(t, &repo_model.Collaboration{UserID: blockee.ID, RepoID: repoIDs[index]})
		unittest.AssertNotExistsBean(t, &issues_model.IssueAssignees{IssueID: issueIDs[index], AssigneeID: blockee.ID})
	}
}
