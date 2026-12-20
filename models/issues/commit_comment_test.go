// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues_test

import (
	"testing"

	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCommitCommentCRUD(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	ctx := t.Context()
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})

	sha := "65f1bf27bc3bf70f64657658635e66094edbcb4d"

	// Create right-side inline comment
	cRight, err := issues_model.CreateCommitComment(ctx, &issues_model.CreateCommitCommentOpts{
		Doer:      user2,
		Repo:      repo1,
		CommitSHA: sha,
		TreePath:  "README.md",
		Line:      1,
		Content:   "Right side inline comment",
	})
	require.NoError(t, err)
	assert.Equal(t, issues_model.CommentTypeCommitComment, cRight.Type)
	assert.Equal(t, int64(0), cRight.IssueID)
	assert.Contains(t, cRight.HashTag(), "commitcomment-")
	assert.True(t, cRight.Type.HasContentSupport())
	assert.True(t, cRight.Type.HasAttachmentSupport())

	// LoadIssue guard must succeed with nil error and nil Issue
	require.NoError(t, cRight.LoadIssue(ctx))
	assert.Nil(t, cRight.Issue)

	// Cross-repo isolation via GetCommentWithRepoID
	got, err := issues_model.GetCommentWithRepoID(ctx, repo1.ID, cRight.ID)
	require.NoError(t, err)
	assert.Equal(t, cRight.ID, got.ID)

	_, err = issues_model.GetCommentWithRepoID(ctx, repo2.ID, cRight.ID)
	assert.True(t, issues_model.IsErrCommentNotExist(err))

	// Create left-side inline comment and general comment
	cLeft, err := issues_model.CreateCommitComment(ctx, &issues_model.CreateCommitCommentOpts{
		Doer:      user2,
		Repo:      repo1,
		CommitSHA: sha,
		TreePath:  "README.md",
		Line:      -2,
		Content:   "Left side inline comment",
	})
	require.NoError(t, err)

	cGeneral, err := issues_model.CreateCommitComment(ctx, &issues_model.CreateCommitCommentOpts{
		Doer:      user2,
		Repo:      repo1,
		CommitSHA: sha,
		Content:   "General commit comment",
	})
	require.NoError(t, err)

	// Fetch grouped comments
	inline, general, err := issues_model.FetchCommitCodeComments(ctx, repo1, sha)
	require.NoError(t, err)
	require.Len(t, inline["README.md"][1], 1)
	require.Len(t, inline["README.md"][-2], 1)
	assert.Equal(t, cRight.ID, inline["README.md"][1][0].ID)
	assert.Equal(t, cLeft.ID, inline["README.md"][-2][0].ID)
	require.Len(t, general, 1)
	assert.Equal(t, cGeneral.ID, general[0].ID)

	// Counts & poster IDs
	counts, err := issues_model.CountCommitCommentsBySHAs(ctx, repo1.ID, []string{sha, "deadbeef"})
	require.NoError(t, err)
	assert.Equal(t, int64(3), counts[sha])
	assert.Equal(t, int64(0), counts["deadbeef"])

	posters, err := issues_model.FindCommitCommentPosterIDs(ctx, repo1.ID, sha)
	require.NoError(t, err)
	assert.Equal(t, []int64{user2.ID}, posters)

	// Wrong repo delete fails
	err = issues_model.DeleteCommitComment(ctx, repo2.ID, cRight.ID)
	assert.True(t, issues_model.IsErrCommentNotExist(err))

	// Valid delete succeeds
	require.NoError(t, issues_model.DeleteCommitComment(ctx, repo1.ID, cRight.ID))
	_, err = issues_model.GetCommentByID(ctx, cRight.ID)
	assert.True(t, issues_model.IsErrCommentNotExist(err))

	// Repo-wide cleanup deletes remaining commit comments
	require.NoError(t, issues_model.DeleteCommitCommentsByRepoID(ctx, repo1.ID))
	remaining, err := issues_model.FindCommitCommentsByCommitSHA(ctx, repo1.ID, sha)
	require.NoError(t, err)
	assert.Empty(t, remaining)
}
