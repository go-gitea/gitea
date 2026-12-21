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
	ctx := t.Context()
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	duplicate := issues_model.CloseIssueOptions{StateReason: api.IssueStateReasonDuplicate, DuplicateIssueID: 5}
	commentFilter := &issues_model.Comment{IssueID: issue.ID}

	closeComment, err := issues_model.CloseIssue(ctx, issue, doer, duplicate)
	require.NoError(t, err)
	issue = unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: issue.ID})
	assert.True(t, issue.IsClosed)
	assert.Equal(t, duplicate.StateReason, issue.StateReason)
	assert.Equal(t, duplicate.DuplicateIssueID, issue.DuplicateIssueID)
	closeComment = unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{ID: closeComment.ID})
	assert.Equal(t, issues_model.CommentTypeClose, closeComment.Type)
	require.NotNil(t, closeComment.CommentMetaData)
	assert.Equal(t, duplicate.StateReason, closeComment.CloseReason())
	assert.Equal(t, duplicate.DuplicateIssueID, closeComment.CommentMetaData.DuplicateIssueID)

	_, err = issues_model.ReopenIssue(ctx, issue, doer)
	require.NoError(t, err)
	issue = unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: issue.ID})
	assert.False(t, issue.IsClosed)
	assert.Equal(t, api.IssueStateReasonReopened, issue.StateReason)
	assert.Zero(t, issue.DuplicateIssueID)

	openIssue := *issue
	commentCount := unittest.GetCount(t, commentFilter)
	err = issues_model.ChangeCloseReason(ctx, issue, doer, duplicate)
	require.ErrorIs(t, err, issues_model.ErrIssueAlreadyChanged)
	issue = unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: issue.ID})
	assert.Equal(t, &openIssue, issue)
	unittest.AssertCount(t, commentFilter, commentCount)

	issue.MilestoneID = 1
	require.NoError(t, issues_model.UpdateIssueCols(ctx, issue, "milestone_id"))
	_, err = issues_model.CloseIssue(ctx, issue, doer)
	require.NoError(t, err)
	issue = unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: issue.ID})
	assert.Equal(t, api.IssueStateReasonCompleted, issue.StateReason)
	closedAt := issue.CreatedUnix + 1
	issue.ClosedUnix = closedAt
	require.NoError(t, issues_model.UpdateIssueCols(ctx, issue, "closed_unix"))
	repoBefore := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: issue.RepoID})
	labelBefore := unittest.AssertExistsAndLoadBean(t, &issues_model.Label{ID: 1})
	milestoneBefore := unittest.AssertExistsAndLoadBean(t, &issues_model.Milestone{ID: issue.MilestoneID})
	commentCount = unittest.GetCount(t, commentFilter)

	staleIssue := *issue
	require.NoError(t, issues_model.ChangeCloseReason(ctx, issue, doer, duplicate))
	require.ErrorIs(t, issues_model.ChangeCloseReason(ctx, &staleIssue, doer, duplicate), issues_model.ErrIssueAlreadyChanged)
	issue = unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: issue.ID})
	assert.True(t, issue.IsClosed)
	assert.Equal(t, closedAt, issue.ClosedUnix)
	assert.Equal(t, duplicate.StateReason, issue.StateReason)
	assert.Equal(t, duplicate.DuplicateIssueID, issue.DuplicateIssueID)
	repoAfter := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: issue.RepoID})
	assert.Equal(t, repoBefore.NumIssues, repoAfter.NumIssues)
	assert.Equal(t, repoBefore.NumClosedIssues, repoAfter.NumClosedIssues)
	assert.Equal(t, labelBefore, unittest.AssertExistsAndLoadBean(t, &issues_model.Label{ID: labelBefore.ID}))
	assert.Equal(t, milestoneBefore, unittest.AssertExistsAndLoadBean(t, &issues_model.Milestone{ID: milestoneBefore.ID}))

	comments, err := issues_model.FindComments(ctx, &issues_model.FindCommentsOptions{IssueID: issue.ID, Type: issues_model.CommentTypeUndefined})
	require.NoError(t, err)
	require.Len(t, comments, commentCount+1)
	changedComment := comments[len(comments)-1]
	assert.Equal(t, issues_model.CommentTypeClose, changedComment.Type)
	require.NotNil(t, changedComment.CommentMetaData)
	assert.Equal(t, duplicate.StateReason, changedComment.CloseReason())
	assert.Equal(t, duplicate.DuplicateIssueID, changedComment.CommentMetaData.DuplicateIssueID)

	pull := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 2})
	_, err = issues_model.CloseIssue(ctx, pull, doer, duplicate)
	require.NoError(t, err)
	pull = unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: pull.ID})
	assert.True(t, pull.IsClosed)
	assert.Empty(t, pull.StateReason)
	assert.Empty(t, pull.EffectiveStateReason())
	assert.Zero(t, pull.DuplicateIssueID)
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
