// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues_test

import (
	"testing"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateIssueAttachmentsCrossRepo(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	// attachment id 2 belongs to repo 2 / issue 4; issue 1 lives in repo 1
	issue1 := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
	foreign := unittest.AssertExistsAndLoadBean(t, &repo_model.Attachment{ID: 2})
	require.NotEqual(t, issue1.RepoID, foreign.RepoID)

	// re-linking a foreign repo's attachment by UUID must be rejected
	err := issues_model.UpdateIssueAttachments(t.Context(), issue1.ID, []string{foreign.UUID})
	assert.ErrorIs(t, err, util.ErrPermissionDenied)

	// the foreign attachment must be left untouched
	reloaded := unittest.AssertExistsAndLoadBean(t, &repo_model.Attachment{ID: 2})
	assert.Equal(t, foreign.IssueID, reloaded.IssueID)
}

func TestUpdateCommentAttachmentsBackfillsLegacyRepoID(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	// A commit comment (IssueID == 0) on a repository. Commit comments are not
	// attached to an issue, so attachment validation goes through
	// validateAttachmentForRepo rather than validateAttachmentForIssue.
	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	comment := &issues_model.Comment{
		Type:    issues_model.CommentTypeComment,
		IssueID: 0,
		Content: "legacy attachment on a commit comment",
	}
	require.NoError(t, db.Insert(t.Context(), comment))

	// Attachment 10 is a legacy upload: repo_id == 0 and created before the
	// LegacyAttachmentMissingRepoIDCutoff. It must be adopted into repo 1 and
	// linked to the comment instead of being rejected as "does not belong to repo".
	legacy := unittest.AssertExistsAndLoadBean(t, &repo_model.Attachment{ID: 10})
	require.Zero(t, legacy.RepoID)
	require.Less(t, legacy.CreatedUnix, repo_model.LegacyAttachmentMissingRepoIDCutoff)

	err := issues_model.UpdateCommentAttachments(t.Context(), comment, repo1.ID, []string{legacy.UUID})
	require.NoError(t, err)

	reloaded := unittest.AssertExistsAndLoadBean(t, &repo_model.Attachment{ID: 10})
	assert.Equal(t, repo1.ID, reloaded.RepoID)
	assert.Equal(t, comment.ID, reloaded.CommentID)
}

func TestUpdateCommentAttachmentsRejectsForeignRepo(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	comment := &issues_model.Comment{
		Type:    issues_model.CommentTypeComment,
		IssueID: 0,
		Content: "foreign attachment must be rejected",
	}
	require.NoError(t, db.Insert(t.Context(), comment))

	// Attachment 2 belongs to repo 2; attaching it to a repo 1 comment must fail.
	foreign := unittest.AssertExistsAndLoadBean(t, &repo_model.Attachment{ID: 2})
	require.NotEqual(t, repo1.ID, foreign.RepoID)

	err := issues_model.UpdateCommentAttachments(t.Context(), comment, repo1.ID, []string{foreign.UUID})
	assert.ErrorIs(t, err, util.ErrPermissionDenied)

	reloaded := unittest.AssertExistsAndLoadBean(t, &repo_model.Attachment{ID: 2})
	assert.Zero(t, reloaded.CommentID)
}
