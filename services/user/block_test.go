// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"strconv"
	"testing"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanBlockAndUnblockUser(t *testing.T) {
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

	user28 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28})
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

func TestBlockUserRemovesAllRelations(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	blocker := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 33})
	blockee := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
	issueRepo := &repo_model.Repository{OwnerID: blocker.ID, LowerName: "issues"}
	require.NoError(t, db.Insert(t.Context(), issueRepo))

	for i := range 60 {
		repo := &repo_model.Repository{OwnerID: blocker.ID, LowerName: strconv.Itoa(i)}
		require.NoError(t, db.Insert(t.Context(), repo))
		require.NoError(t, db.Insert(t.Context(), &repo_model.Collaboration{RepoID: repo.ID, UserID: blockee.ID}))
		require.NoError(t, db.Insert(t.Context(), &repo_model.Star{UID: blockee.ID, RepoID: repo.ID}))
		require.NoError(t, db.Insert(t.Context(), &repo_model.Watch{UserID: blockee.ID, RepoID: repo.ID, Mode: repo_model.WatchModeNormal}))

		issue := &issues_model.Issue{RepoID: issueRepo.ID, Index: int64(i)}
		require.NoError(t, db.Insert(t.Context(), issue))
		require.NoError(t, db.Insert(t.Context(), &issues_model.IssueAssignees{IssueID: issue.ID, AssigneeID: blockee.ID}))
	}

	require.NoError(t, BlockUser(t.Context(), blocker, blocker, blockee, ""))

	unittest.AssertNotExistsBean(t, &repo_model.Collaboration{UserID: blockee.ID})
	unittest.AssertNotExistsBean(t, &repo_model.Star{UID: blockee.ID})
	unittest.AssertNotExistsBean(t, &repo_model.Watch{UserID: blockee.ID})
	unittest.AssertNotExistsBean(t, &issues_model.IssueAssignees{AssigneeID: blockee.ID})
}
