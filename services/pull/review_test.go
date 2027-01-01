// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"
	"gitea.dev/services/gitdiff"
	pull_service "gitea.dev/services/pull"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDismissReview(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	pull := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{})
	assert.NoError(t, pull.LoadIssue(t.Context()))
	issue := pull.Issue
	assert.NoError(t, issue.LoadRepo(t.Context()))
	reviewer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	review, err := issues_model.CreateReview(t.Context(), issues_model.CreateReviewOptions{
		Issue:    issue,
		Reviewer: reviewer,
		Type:     issues_model.ReviewTypeReject,
	})

	assert.NoError(t, err)
	for _, hasMerged := range []bool{false, true} {
		issue.IsClosed = !hasMerged
		pull.HasMerged = hasMerged
		assert.NoError(t, issues_model.UpdateIssueCols(t.Context(), issue, "is_closed"))
		assert.NoError(t, pull.UpdateCols(t.Context(), "has_merged"))
		_, err = pull_service.DismissReview(t.Context(), review.ID, issue.RepoID, "", &user_model.User{}, false, false)
		assert.Error(t, err)
		assert.True(t, pull_service.IsErrDismissRequestOnClosedPR(err))
	}
}

func TestCreateCodeCommentContextOfUnchangedLine(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 6})
	require.NoError(t, pr.LoadBaseRepo(ctx))

	numberedLines := func(prefix string, count int) string {
		var sb strings.Builder
		for i := range count {
			_, _ = fmt.Fprintf(&sb, "%s %d\n", prefix, i+1)
		}
		return sb.String()
	}

	// "old 10" was last changed by the first commit (line 10), it is line 15 in the merge base and line 17 in the PR head
	const treePath = "unchanged-line.txt"
	oldLines := numberedLines("old", 20)
	baseLines := numberedLines("base", 5) + oldLines
	headLines := numberedLines("head", 2) + baseLines

	headRef := pr.GetGitHeadRefName()
	require.NoError(t, git.ForceFastImport(ctx, pr.BaseRepo, []git.FastImportCommand{
		{Ref: headRef, Files: []git.FastImportFile{{Path: treePath, Content: oldLines}}},
		{Ref: headRef, From: ":1", Files: []git.FastImportFile{{Path: treePath, Content: baseLines}}},
		{Ref: headRef, From: ":2", Files: []git.FastImportFile{{Path: treePath, Content: headLines}, {Path: "long-line.txt", Content: "short\n"}}},
	}))

	gitRepo, err := git.OpenRepository(ctx, pr.BaseRepo)
	require.NoError(t, err)
	defer gitRepo.Close()

	headCommit, err := gitRepo.GetCommit(ctx, headRef)
	require.NoError(t, err)
	mergeBase, err := headCommit.ParentID(0)
	require.NoError(t, err)
	mergeBaseCommit, err := gitRepo.GetCommit(ctx, mergeBase.String())
	require.NoError(t, err)
	lineCommitID, err := mergeBaseCommit.ParentID(0)
	require.NoError(t, err)
	pr.MergeBase = mergeBase.String()
	require.NoError(t, pr.UpdateCols(ctx, "merge_base"))

	for _, c := range []struct {
		name     string
		line     int64
		start    int64
		doerID   int64
		commitID string
	}{
		{"NewSideRangeAndReply", 17, 5, 2, ""},
		{"OldSide", -15, 0, 2, ""},
		{"UnknownReviewCommit", 17, 0, 4, strings.Repeat("a", 40)},
	} {
		t.Run(c.name, func(t *testing.T) {
			doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: c.doerID})
			issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: pr.IssueID})
			require.NoError(t, issue.LoadRepo(ctx))
			comment, err := pull_service.CreateCodeComment(ctx, doer, gitRepo, issue, issues_model.CodeLines{Start: c.start, End: c.line}, "test", treePath, true, c.commitID, nil)
			require.NoError(t, err)
			assert.True(t, strings.HasSuffix(comment.Patch, "\n old 10\n"), "patch: %q", comment.Patch)
			if c.start != 0 {
				assert.Equal(t, issues_model.CodeLines{CommitID: headCommit.ID.String(), Start: c.start, End: c.line}, comment.CodeLines())

				reply, err := pull_service.ReplyToCodeComment(ctx, doer, issue, comment, "test", "", nil)
				require.NoError(t, err)
				assert.Equal(t, comment.CodeThreadID(), reply.CodeThreadID())
				assert.Equal(t, comment.CodeLines(), reply.CodeLines())
				assert.Equal(t, comment.Patch, reply.Patch)
			}
			if c.line > 0 {
				assert.Equal(t, lineCommitID.String(), comment.CommitSHA)
			}
		})
	}

	t.Run("PendingReviewFromBeforePush", func(t *testing.T) {
		doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 8})
		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: pr.IssueID})
		_, err := pull_service.CreateCodeComment(ctx, doer, gitRepo, issue, issues_model.CodeLines{End: 1}, "test", treePath, true, mergeBase.String(), nil)
		require.NoError(t, err)
		comment, err := pull_service.CreateCodeComment(ctx, doer, gitRepo, issue, issues_model.CodeLines{End: 7}, "test", treePath, true, headCommit.ID.String(), nil)
		require.NoError(t, err)
		assert.Equal(t, mergeBase.String(), comment.CommitSHA)
	})

	t.Run("CommitOfUnreadableCode", func(t *testing.T) {
		require.NoError(t, git.ForceFastImport(ctx, pr.BaseRepo, []git.FastImportCommand{
			{Ref: "refs/heads/unrelated", Files: []git.FastImportFile{{Path: treePath, Content: numberedLines("secret", 20)}}},
		}))
		for doerID, canReadCode := range map[int64]bool{2: true, 10: false} {
			doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: doerID})
			issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: pr.IssueID})
			comment, err := pull_service.CreateCodeComment(ctx, doer, gitRepo, issue, issues_model.CodeLines{End: 17}, "test", treePath, true, "refs/heads/unrelated", nil)
			require.NoError(t, err)
			assert.Equal(t, canReadCode, strings.Contains(comment.Patch, "secret"), "patch: %q", comment.Patch)
			assert.Equal(t, canReadCode, comment.CodeCommitID() != headCommit.ID.String())
		}
	})

	t.Run("ReplyToOtherUsersPendingReview", func(t *testing.T) {
		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: pr.IssueID})
		require.NoError(t, issue.LoadRepo(ctx))
		pendingComment, err := pull_service.CreateCodeComment(ctx, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}), gitRepo, issue, issues_model.CodeLines{End: 17}, "test", treePath, true, "", nil)
		require.NoError(t, err)
		_, err = pull_service.ReplyToCodeComment(ctx, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4}), issue, pendingComment, "test", "", nil)
		assert.True(t, issues_model.IsErrReviewNotExist(err), "got: %v", err)
	})

	t.Run("StoredRevisionExpression", func(t *testing.T) {
		doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: pr.IssueID})
		_, err := issues_model.CreateReview(ctx, issues_model.CreateReviewOptions{Type: issues_model.ReviewTypePending, Reviewer: doer, Issue: issue, CommitID: headRef + "~1"})
		require.NoError(t, err)
		comment, err := pull_service.CreateCodeComment(ctx, doer, gitRepo, issue, issues_model.CodeLines{End: 1}, "test", treePath, true, "", nil)
		require.NoError(t, err)
		assert.Equal(t, headCommit.ID.String(), comment.CommitSHA)
	})

	t.Run("FollowLinesAfterPush", func(t *testing.T) {
		doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: pr.IssueID})
		require.NoError(t, issue.LoadRepo(ctx))
		create := func(path string, start, end int64, commitID string) *issues_model.Comment {
			comment, err := pull_service.CreateCodeComment(ctx, doer, gitRepo, issue, issues_model.CodeLines{CommitID: commitID, Start: start, End: end}, "test", path, true, commitID, nil)
			require.NoError(t, err)
			return comment
		}
		reload := func(comment *issues_model.Comment) *issues_model.Comment {
			return unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{ID: comment.ID})
		}
		oldHead := headCommit.ID.String()
		commentWithoutCommit := &issues_model.Comment{Type: issues_model.CommentTypeCode, PosterID: doer.ID, IssueID: issue.ID, TreePath: treePath, Line: 1}
		legacy := &issues_model.Comment{
			Type: issues_model.CommentTypeCode, PosterID: doer.ID, IssueID: issue.ID, TreePath: treePath, Line: 4,
			CommentMetaData: &issues_model.CommentMetaData{CodeCommitID: oldHead, CodeStartLine: -2},
		}
		require.NoError(t, db.Insert(ctx, commentWithoutCommit, legacy))
		belowLongLine := create("long-line.txt", 1, 1, oldHead)
		moved, partlyChanged, changed := create(treePath, 5, 17, oldHead), create(treePath, 2, 4, oldHead), create(treePath, 3, 3, oldHead)
		mixed := create(treePath, 2, -1, "") // the push deletes base 1 before the additions
		mixedChanged := create(treePath, 3, -3, "")
		fromLeft, err := pull_service.CreateCodeComment(ctx, doer, gitRepo, issue, issues_model.CodeLines{StartCommitID: lineCommitID.String(), Start: -8, End: 17}, "test", treePath, true, oldHead, nil)
		require.NoError(t, err)
		assert.Contains(t, mixed.Patch, "+head 2\n base 1")
		oldSide := create(treePath, -8, -10, lineCommitID.String())
		assert.Equal(t, issues_model.CodeLines{CommitID: mergeBase.String(), Start: -13, End: -15}, oldSide.CodeLines())

		require.NoError(t, git.ForceFastImport(ctx, pr.BaseRepo, []git.FastImportCommand{
			{Ref: headRef, From: headCommit.ID.String(), Files: []git.FastImportFile{
				{Path: treePath, Content: "new\n" + strings.Replace(headLines, "base 1\n", "changed\n", 1)},
				{Path: "long-line.txt", Content: strings.Repeat("x", 1024*1024) + "\nshort\n"},
			}},
		}))
		newHead, err := gitRepo.GetRefCommitID(ctx, headRef)
		require.NoError(t, err)
		defer test.MockVariableValue(&git.BlameTimeout, time.Nanosecond)()
		require.ErrorIs(t, pull_service.SyncCodeComments(ctx, pr), context.DeadlineExceeded)

		moved, partlyChanged, changed = reload(moved), reload(partlyChanged), reload(changed)
		assert.Equal(t, issues_model.CodeLines{CommitID: newHead, Start: 6, End: 18}, moved.CodeLines())
		assert.Equal(t, issues_model.CodeLines{CommitID: oldHead, Start: 5, End: 17}, moved.OriginalCodeLines())
		assert.Nil(t, moved.CommentMetaData.CodeBeforeChange)
		assert.True(t, changed.Invalidated)
		assert.Equal(t, issues_model.CodeLines{CommitID: newHead, Start: -2, End: 5}, reload(legacy).CodeLines())
		mixed = reload(mixed)
		assert.False(t, mixed.Invalidated)
		assert.Equal(t, issues_model.CodeLines{StartCommitID: newHead, Start: 3, CommitID: mergeBase.String(), End: -1}, mixed.CodeLines())
		assert.Equal(t, issues_model.CodeLines{StartCommitID: oldHead, Start: 2, CommitID: mergeBase.String(), End: -1}, mixed.OriginalCodeLines())
		assert.True(t, reload(mixedChanged).Invalidated)
		assert.Equal(t, issues_model.CodeLines{StartCommitID: mergeBase.String(), Start: -13, CommitID: newHead, End: 18}, reload(fromLeft).CodeLines())
		mixedReply, err := pull_service.ReplyToCodeComment(ctx, doer, issue, mixed, "reply", mergeBase.String(), nil)
		require.NoError(t, err)
		assert.Equal(t, mixed.CodeLines(), mixedReply.CodeLines())
		assert.False(t, reload(oldSide).Invalidated)
		assert.EqualValues(t, 2, reload(belowLongLine).Line)

		replyFrom := func(commitID string) *issues_model.Comment {
			reply, err := pull_service.ReplyToCodeComment(ctx, doer, issue, partlyChanged, "test", commitID, nil)
			require.NoError(t, err)
			return reply
		}
		for _, comment := range []*issues_model.Comment{partlyChanged, create(treePath, 2, 4, oldHead), replyFrom(oldHead)} {
			assert.Equal(t, issues_model.CodeLines{CommitID: newHead, Start: 3, End: 5}, comment.CodeLines())
			assert.Equal(t, issues_model.CodeLines{CommitID: oldHead, Start: 2, End: 4}, comment.OriginalCodeLines())
			assert.Equal(t, comment.CommentMetaData.CodeOriginal, comment.CommentMetaData.CodeBeforeChange)
			assert.Contains(t, comment.Patch, "base 1")
		}
		removedLine, err := pull_service.CreateCodeComment(ctx, doer, gitRepo, issue, issues_model.CodeLines{End: -1}, "test", treePath, true, oldHead, nil)
		require.NoError(t, err)
		assert.NotContains(t, removedLine.Patch, "+changed")
		assert.Equal(t, oldHead, removedLine.CommitSHA)
		reply := replyFrom(newHead)
		assert.Equal(t, partlyChanged.OriginalCodeLines(), reply.OriginalCodeLines())
		assert.Nil(t, reply.CommentMetaData.CodeBeforeChange)
		reply.MoveCodeLines(issues_model.CodeLines{CommitID: "next", Start: 3, End: 5}, false)
		assert.Equal(t, issues_model.CodeLines{CommitID: newHead, Start: 3, End: 5}, *reply.CommentMetaData.CodeBeforeChange)

		displayed, err := gitdiff.FollowCodeComments(ctx, gitRepo, map[int64]issues_model.CommentList{
			1: {create(treePath, 1, 1, newHead), commentWithoutCommit, {Line: 1, Invalidated: true}}, 3: {changed}, 5: {partlyChanged}, 18: {moved}, -15: {oldSide},
		}, lineCommitID.String(), oldHead, false)
		require.NoError(t, err)
		assert.Equal(t, map[int64]issues_model.CommentList{1: {commentWithoutCommit}, 3: {changed}, 4: {partlyChanged}, 17: {moved}, -10: {oldSide}}, displayed)
		assert.False(t, changed.Invalidated)
	})
}

func TestCreateCodeCommentUnknownCommitID(t *testing.T) {
	unittest.PrepareTestEnv(t)
	ctx := t.Context()
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	// org3/repo3.git: "test_branch" exists, but "refs/pull/2/head" (PR ID: 6) doesn't exist yet
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 6})
	require.NoError(t, pr.LoadBaseRepo(ctx))
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: pr.IssueID})
	require.NoError(t, issue.LoadRepo(ctx))

	gitRepo, err := git.OpenRepository(ctx, pr.BaseRepo)
	require.NoError(t, err)
	defer gitRepo.Close()

	const treePath = "file.txt"

	t.Run("RollbackOnFailure", func(t *testing.T) {
		// the PR head ref doesn't exist yet, so creating the comment fails
		_, err := gitRepo.GetCommit(ctx, pr.GetGitHeadRefName())
		require.ErrorIs(t, err, util.ErrNotExist)
		_, err = pull_service.CreateCodeComment(ctx, doer, gitRepo, issue, issues_model.CodeLines{End: 1}, "test", treePath, true, "", nil)
		require.Error(t, err)
		_, err = issues_model.GetCurrentReview(ctx, doer, issue)
		assert.True(t, issues_model.IsErrReviewNotExist(err), "got: %v", err)
	})

	t.Run("FallbackToHead", func(t *testing.T) {
		headCommitID, err := gitRepo.GetBranchCommitID(ctx, pr.HeadBranch)
		require.NoError(t, err)
		require.NoError(t, git.UpdateRef(ctx, gitRepo, pr.GetGitHeadRefName(), headCommitID))
		// the first comment creates the pending review with the unknown commit, the second one reuses it
		for i, commitID := range []string{strings.Repeat("a", 40), headCommitID} {
			comment, err := pull_service.CreateCodeComment(ctx, doer, gitRepo, issue, issues_model.CodeLines{End: int64(i + 1)}, "test", treePath, true, commitID, nil)
			require.NoError(t, err)
			assert.Equal(t, headCommitID, comment.CommitSHA)
		}

		_, err = pull_service.CreateCodeComment(ctx, doer, gitRepo, issue, issues_model.CodeLines{End: 1}, "test", treePath, true, ":/.", nil)
		assert.ErrorIs(t, err, util.ErrNotExist)

		review, _, err := pull_service.SubmitReview(ctx, doer, gitRepo, issue, issues_model.ReviewTypeComment, "", headCommitID[:7], nil)
		require.NoError(t, err)
		assert.Equal(t, headCommitID, review.CommitID)
	})
}
