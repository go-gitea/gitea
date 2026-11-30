// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issue

import (
	"testing"

	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCreateRefCommentTrimsCommitSHA verifies that CreateRefComment trims
// whitespace from the commit SHA before the emptiness check, so a
// whitespace-only SHA is rejected instead of creating a comment with a blank
// commit_sha. It also verifies a real SHA still creates the comment.
func TestCreateRefCommentTrimsCommitSHA(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

	issue, err := issues_model.GetIssueByID(t.Context(), 1)
	require.NoError(t, err)
	issue.Repo = repo

	// Whitespace-only commit SHA must be rejected (trimmed to empty).
	err = CreateRefComment(t.Context(), doer, issue, repo.ID, "content", "  \n\t ")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty commit SHA")

	// A real commit SHA creates a commit-reference comment.
	err = CreateRefComment(t.Context(), doer, issue, repo.ID, "content", "abcdef1")
	require.NoError(t, err)
	unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{
		Type:      issues_model.CommentTypeCommitRef,
		IssueID:   issue.ID,
		CommitSHA: "abcdef1",
	})
}