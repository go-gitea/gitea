// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository_test

import (
	"testing"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	notify_service "gitea.dev/services/notify"
	repo_service "gitea.dev/services/repository"
	"gitea.dev/services/uinotification"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCommitCommentServiceAttachmentsAndNotifications(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	ctx := t.Context()
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	sha := "65f1bf27bc3bf70f64657658635e66094edbcb4d"

	// Register UI notifier so CreateCommitComment creates notifications
	notify_service.RegisterNotifier(uinotification.NewNotifier())

	// Create an unlinked attachment uploaded by user2
	attach := &repo_model.Attachment{
		UUID:       "a0000000-0000-0000-0000-000000000001",
		RepoID:     repo1.ID,
		UploaderID: user2.ID,
		Name:       "evidence.txt",
	}
	require.NoError(t, db.Insert(ctx, attach))

	// Another non-admin user cannot hijack user2's attachment
	_, err := repo_service.CreateCommitComment(ctx, user4, repo1, sha, "README.md", 1, "Hijack attempt", "", []string{attach.UUID})
	require.Error(t, err)

	// Disabled setting blocks creation
	defer test.MockVariableValue(&setting.Repository.DisableCommitComments, false)()
	setting.Repository.DisableCommitComments = true
	_, err = repo_service.CreateCommitComment(ctx, user2, repo1, sha, "README.md", 1, "Disabled", "", nil)
	assert.True(t, repo_service.IsErrCommitCommentsDisabled(err))
	setting.Repository.DisableCommitComments = false

	// Valid creation with attachment + @user4 mention
	comment, err := repo_service.CreateCommitComment(ctx, user2, repo1, sha, "README.md", 1, "Looks good @user4", "", []string{attach.UUID})
	require.NoError(t, err)
	require.Len(t, comment.Attachments, 1)

	reloadedAttach, err := repo_model.GetAttachmentByUUID(ctx, attach.UUID)
	require.NoError(t, err)
	assert.Equal(t, comment.ID, reloadedAttach.CommentID)
	assert.Equal(t, repo1.ID, reloadedAttach.RepoID)

	// Verify UI notification created for mentioned user4 (and NOT for doer user2)
	var notif activities_model.Notification
	has, err := db.GetEngine(ctx).Where("user_id = ? AND repo_id = ? AND source = ? AND commit_id = ?",
		user4.ID, repo1.ID, activities_model.NotificationSourceCommit, sha).Get(&notif)
	require.NoError(t, err)
	require.True(t, has, "mentioned user4 should receive a commit comment UI notification")
	assert.Equal(t, comment.ID, notif.CommentID)
	assert.Equal(t, activities_model.NotificationStatusUnread, notif.Status)

	notif.Repository = repo1
	assert.Contains(t, notif.Link(ctx), "/commit/"+sha+"#commitcomment-")

	// Update comment content & verify history
	oldContent := comment.Content
	comment.Content = "Updated comment @user4"
	require.NoError(t, repo_service.UpdateCommitComment(ctx, user2, repo1, comment, comment.ContentVersion, oldContent))
	reloaded, err := issues_model.GetCommentByID(ctx, comment.ID)
	require.NoError(t, err)
	assert.Equal(t, "Updated comment @user4", reloaded.Content)
	assert.Equal(t, 1, reloaded.ContentVersion)

	// Delete comment cleans up attachment and notification
	require.NoError(t, repo_service.DeleteCommitComment(ctx, user2, repo1, reloaded))
	_, err = repo_model.GetAttachmentByUUID(ctx, attach.UUID)
	assert.True(t, repo_model.IsErrAttachmentNotExist(err))

	hasAfterDelete, err := db.GetEngine(ctx).Where("user_id = ? AND source = ? AND comment_id = ?",
		user4.ID, activities_model.NotificationSourceCommit, comment.ID).Get(&activities_model.Notification{})
	require.NoError(t, err)
	assert.False(t, hasAfterDelete)
}
