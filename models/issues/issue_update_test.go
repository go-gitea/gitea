// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues_test

import (
	"testing"

	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIssueCloseReason(t *testing.T) {
	unittest.PrepareTestEnv(t)
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
	duplicate := issues_model.CloseIssueOptions{StateReason: api.IssueStateReasonDuplicate, DuplicateIssueID: 5}

	_, err := issues_model.CloseIssue(t.Context(), issue, doer)
	require.NoError(t, err)
	assert.Equal(t, api.IssueStateReasonCompleted, issue.StateReason)
	issue.ClosedUnix = issue.CreatedUnix
	require.NoError(t, issues_model.UpdateIssueCols(t.Context(), issue, "closed_unix"))
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: issue.RepoID})

	staleIssue := *issue
	comment, err := issues_model.CloseIssue(t.Context(), issue, doer, duplicate)
	require.NoError(t, err)
	assert.Equal(t, &issues_model.CommentMetaData{StateReason: duplicate.StateReason, DuplicateIssueID: duplicate.DuplicateIssueID}, comment.CommentMetaData)
	_, err = issues_model.CloseIssue(t.Context(), issue, doer, duplicate)
	assert.True(t, issues_model.IsErrIssueIsClosed(err))
	_, err = issues_model.CloseIssue(t.Context(), &staleIssue, doer, duplicate)
	assert.ErrorIs(t, err, issues_model.ErrIssueAlreadyChanged)

	issue = unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: issue.ID})
	assert.Equal(t, duplicate.StateReason, issue.StateReason)
	assert.Equal(t, duplicate.DuplicateIssueID, issue.DuplicateIssueID)
	assert.Equal(t, issue.CreatedUnix, issue.ClosedUnix)
	assert.Equal(t, repo.NumClosedIssues, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: repo.ID}).NumClosedIssues)
}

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
