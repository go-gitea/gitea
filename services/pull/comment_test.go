// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"testing"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/json"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSpliceCodeSuggestionsRejectsOverlap(t *testing.T) {
	_, err := spliceCodeSuggestions([]byte("first\nsecond\nthird\n"), []codeSuggestionEdit{
		{start: 6, end: 19},
		{start: 0, end: 13},
	})
	assert.EqualError(t, err, codeSuggestionReasonPrefix+"overlap")
}

func TestValidateSuggestionLinesKeepsFileFormat(t *testing.T) {
	const head = "\ufeffa\r\nb\r\nc"
	for _, c := range []struct {
		line                 int64
		suggestion, expected string
	}{
		{1, "A\n", "A\r\n"},
		{2, "B\nB2\n", "B\r\nB2\r\n"},
		{3, "C\nC2\n", "C\r\nC2"},
	} {
		edit, err := validateSuggestionLines([]byte(head), c.line, c.line, c.suggestion)
		require.NoError(t, err)
		assert.Equal(t, c.expected, string(edit.replacement))
		assert.Equal(t, c.line == 1, edit.start == len("\ufeff"))
	}
}

func TestFollowCodeLine(t *testing.T) {
	hunks := []git.FileDiffHunk{{OldStart: 4, NewCount: 2}, {OldStart: 6, OldCount: 1, NewCount: 1}, {OldStart: 8, OldCount: 2}}
	for index, expected := range []int64{1, 2, 3, 6, 7, 0, 9, 0, 0, 10} {
		assert.Equal(t, expected, followCodeLine(hunks, int64(index)+1), "line %d", index+1)
	}

	for _, c := range []struct {
		start, end, newStart, newEnd int64
		intact                       bool
	}{
		{1, 3, 1, 3, true},
		{4, 5, 6, 7, true},    // lines were added right before the range
		{3, 4, 3, 6, false},   // lines were added inside the range
		{5, 7, 7, 9, false},   // a line inside the range changed
		{7, 10, 9, 10, false}, // lines inside the range were removed
		{5, 6, 0, 0, false},
		{-5, -7, -7, -9, false},
	} {
		start, end, intact := followCodeRange(hunks, c.start, c.end)
		assert.Equal(t, []any{c.newStart, c.newEnd, c.intact}, []any{start, end, intact}, "range %d to %d", c.start, c.end)
	}
}

func TestCreatePushPullComment(t *testing.T) {
	ctx := t.Context()
	require.NoError(t, unittest.PrepareTestDatabase())
	pusher := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	require.NoError(t, pr.LoadIssue(ctx))
	require.NoError(t, pr.LoadBaseRepo(ctx))

	gitRepo, err := git.OpenRepository(ctx, pr.BaseRepo)
	require.NoError(t, err)
	defer gitRepo.Close()

	insertCommitComment := func(t *testing.T, content issues_model.PushActionContent) {
		contentJSON, _ := json.Marshal(content)
		_, err := issues_model.CreateComment(t.Context(), &issues_model.CreateCommentOptions{
			Type:    issues_model.CommentTypePullRequestPush,
			Doer:    pusher,
			Repo:    pr.BaseRepo,
			Issue:   pr.Issue,
			Content: string(contentJSON),
		})
		require.NoError(t, err)
	}

	assertCommitCommentCount := func(t *testing.T, expectedTotalCount, expectedForcePushCount int) {
		comments, err := issues_model.FindComments(t.Context(), &issues_model.FindCommentsOptions{
			IssueID: pr.IssueID,
			Type:    issues_model.CommentTypePullRequestPush,
		})
		require.NoError(t, err)
		totalCount, forcePushCount := len(comments), 0
		for _, comment := range comments {
			pushData, err := comment.GetPushActionContent()
			require.NoError(t, err)
			if pushData.IsForcePush {
				forcePushCount++
			}
		}
		assert.Equal(t, expectedTotalCount, totalCount, "total comment count should match")
		assert.Equal(t, expectedForcePushCount, forcePushCount, "force push comment count should match")
	}

	t.Run("base-branch-only", func(t *testing.T) {
		require.NoError(t, db.TruncateBeans(t.Context(), &issues_model.Comment{}))
		insertCommitComment(t, issues_model.PushActionContent{})
		insertCommitComment(t, issues_model.PushActionContent{})
		assertCommitCommentCount(t, 2, 0)

		baseCommit, err := gitRepo.GetBranchCommit(ctx, pr.BaseBranch)
		assert.NoError(t, err)

		// force push, the old push comments should be deleted, and one new force-push comment should be created.
		// the pushed branch is the same as base branch, so no commit between old and new commit, no regular push comment
		comment, _, err := CreatePushPullComment(t.Context(), pusher, pr, baseCommit.ID.String(), baseCommit.ID.String(), true)
		require.NoError(t, err)
		require.NotNil(t, comment)
		assertCommitCommentCount(t, 1, 1)

		createdData, err := comment.GetPushActionContent()
		require.NoError(t, err)
		assert.True(t, createdData.IsForcePush)
		assert.Equal(t, []string{baseCommit.ID.String(), baseCommit.ID.String()}, createdData.CommitIDs)
	})

	t.Run("force-push-ignores-missing-old-commit", func(t *testing.T) {
		require.NoError(t, db.TruncateBeans(t.Context(), &issues_model.Comment{}))
		headCommit, err := gitRepo.GetBranchCommit(ctx, pr.HeadBranch)
		require.NoError(t, err)

		commitIDZero := git.Sha1ObjectFormat.EmptyObjectID().String()
		comment, _, err := CreatePushPullComment(t.Context(), pusher, pr, commitIDZero, headCommit.ID.String(), true)
		require.NoError(t, err)
		require.NotNil(t, comment)
		createdData, err := comment.GetPushActionContent()
		require.NoError(t, err)
		assert.True(t, createdData.IsForcePush)
		assert.Equal(t, []string{commitIDZero, headCommit.ID.String()}, createdData.CommitIDs)
		assertCommitCommentCount(t, 2, 1)

		// force push again, the old force push comment should not be deleted, new we have 2 force push comments.
		_, _, err = CreatePushPullComment(t.Context(), pusher, pr, commitIDZero, headCommit.ID.String(), true)
		require.NoError(t, err)
		assertCommitCommentCount(t, 3, 2)
	})

	t.Run("head-vs-base-branch", func(t *testing.T) {
		require.NoError(t, db.TruncateBeans(t.Context(), &issues_model.Comment{}))
		insertCommitComment(t, issues_model.PushActionContent{})
		insertCommitComment(t, issues_model.PushActionContent{})
		insertCommitComment(t, issues_model.PushActionContent{})
		insertCommitComment(t, issues_model.PushActionContent{})
		assertCommitCommentCount(t, 4, 0)

		baseCommit, err := gitRepo.GetBranchCommit(ctx, pr.BaseBranch)
		require.NoError(t, err)
		headCommit, err := gitRepo.GetBranchCommit(ctx, pr.HeadBranch)
		require.NoError(t, err)

		_, _, err = CreatePushPullComment(t.Context(), pusher, pr, baseCommit.ID.String(), headCommit.ID.String(), true)
		require.NoError(t, err)
		// 2 comments should exist now: one regular push comment and one force-push comment.
		assertCommitCommentCount(t, 2, 1)
	})

	t.Run("normal-push-skips-commented-commits", func(t *testing.T) {
		require.NoError(t, db.TruncateBeans(t.Context(), &issues_model.Comment{}))
		baseCommitID, err := gitRepo.GetBranchCommitID(ctx, pr.BaseBranch)
		require.NoError(t, err)
		headCommitID, err := gitRepo.GetBranchCommitID(ctx, pr.HeadBranch)
		require.NoError(t, err)
		data, _, err := preparePushPullCommentPushActionContent(ctx, pr, baseCommitID, headCommitID, false)
		require.NoError(t, err)
		require.Len(t, data.CommitIDs, 2)
		insertCommitComment(t, issues_model.PushActionContent{IsForcePush: true, CommitIDs: []string{baseCommitID, headCommitID}})
		insertCommitComment(t, issues_model.PushActionContent{CommitIDs: data.CommitIDs[:1]})
		insertCommitComment(t, issues_model.PushActionContent{CommitIDs: []string{baseCommitID}})

		comment, _, err := CreatePushPullComment(t.Context(), pusher, pr, baseCommitID, headCommitID, false)
		require.NoError(t, err)
		require.NotNil(t, comment)
		createdData, err := comment.GetPushActionContent()
		require.NoError(t, err)
		assert.Equal(t, data.CommitIDs[1:], createdData.CommitIDs)

		_, created, err := CreatePushPullComment(t.Context(), pusher, pr, baseCommitID, headCommitID, false)
		require.NoError(t, err)
		assert.False(t, created)
		assertCommitCommentCount(t, 4, 1)
	})
}
