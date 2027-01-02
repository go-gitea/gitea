// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package uinotification

import (
	"testing"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}

func TestNotifyCommitMention(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	// user8 muted repo1, user5 blocked the pusher
	require.NoError(t, db.Insert(t.Context(), &user_model.Blocking{BlockerID: 5, BlockeeID: 10}))

	opts := notificationOpts{RepoID: 1, CommitID: "abc", CommitTitle: "title", NotificationAuthorID: 10, Mentions: []string{"User4", "user4", "user5", "user8", "user10", "org3", "nobody"}}
	notified, err := notifyCommitMention(t.Context(), opts)
	require.NoError(t, err)
	assert.Equal(t, []int64{4}, notified)
	n := unittest.AssertExistsAndLoadBean(t, &activities_model.Notification{UserID: 4, Source: activities_model.NotificationSourceCommit})
	assert.Equal(t, "abc", n.SubjectRef)
	assert.Equal(t, "title", n.Title)

	opts.RepoID = 2 // private, user4 has no access
	notified, err = notifyCommitMention(t.Context(), opts)
	require.NoError(t, err)
	assert.Empty(t, notified)
}

func TestNotifyRelease(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	// watched by user1, user4, user9 and user11, muted by user8
	opts := notificationOpts{ReleaseID: 1, NotificationAuthorID: 1}
	notified, err := notifyRelease(t.Context(), opts)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{4, 9, 11}, notified)

	_, err = db.GetEngine(t.Context()).ID(1).Cols("is_private").Update(&repo_model.Repository{IsPrivate: true})
	require.NoError(t, err)
	require.NoError(t, db.DeleteBeans(t.Context(), &activities_model.Notification{UserID: 4, Source: activities_model.NotificationSourceRelease}))
	notified, err = notifyRelease(t.Context(), opts)
	require.NoError(t, err)
	assert.Empty(t, notified)
	unittest.AssertNotExistsBean(t, &activities_model.Notification{UserID: 4, Source: activities_model.NotificationSourceRelease})
}

func TestNotifyRepoTransfer(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	require.NoError(t, db.TruncateBeans(t.Context(), &repo_model.RepoTransfer{}))
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	opts := notificationOpts{RepoID: 1, NotificationAuthorID: doer.ID}

	_, err := notifyRepoTransfer(t.Context(), opts)
	require.ErrorIs(t, err, util.ErrNotExist, "the transfer was canceled before the queue was processed")

	for recipientID, expected := range map[int64][]int64{4: {4}, 3: {2, 28}} { // org3: only members who can create repositories
		require.NoError(t, db.TruncateBeans(t.Context(), &repo_model.RepoTransfer{}))
		_, err = db.GetEngine(t.Context()).ID(1).Cols("status").Update(&repo_model.Repository{Status: repo_model.RepositoryReady})
		require.NoError(t, err)
		recipient := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: recipientID})
		require.NoError(t, repo_model.CreatePendingRepositoryTransfer(t.Context(), doer, recipient, 1, nil, false))
		notified, err := notifyRepoTransfer(t.Context(), opts)
		require.NoError(t, err)
		assert.ElementsMatch(t, expected, notified)
	}
}
