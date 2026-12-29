// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"testing"

	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"

	"github.com/stretchr/testify/assert"
)

func Test_ToPullReview(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	reviewer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	review := unittest.AssertExistsAndLoadBean(t, &issues_model.Review{ID: 6})
	assert.Equal(t, reviewer.ID, review.ReviewerID)
	assert.Equal(t, issues_model.ReviewTypePending, review.Type)

	reviewList := []*issues_model.Review{review}

	t.Run("Anonymous User", func(t *testing.T) {
		prList, err := ToPullReviewList(t.Context(), reviewList, nil)
		assert.NoError(t, err)
		assert.Empty(t, prList)
	})

	t.Run("Reviewer Himself", func(t *testing.T) {
		prList, err := ToPullReviewList(t.Context(), reviewList, reviewer)
		assert.NoError(t, err)
		assert.Len(t, prList, 1)
	})

	t.Run("Other User", func(t *testing.T) {
		user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
		prList, err := ToPullReviewList(t.Context(), reviewList, user4)
		assert.NoError(t, err)
		assert.Empty(t, prList)
	})

	t.Run("Admin User", func(t *testing.T) {
		adminUser := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
		prList, err := ToPullReviewList(t.Context(), reviewList, adminUser)
		assert.NoError(t, err)
		assert.Len(t, prList, 1)
	})
}

func TestToPullReviewCommentLines(t *testing.T) {
	comment := &issues_model.Comment{
		Issue: &issues_model.Issue{Repo: &repo_model.Repository{}}, Line: 3,
		CommentMetaData: &issues_model.CommentMetaData{CodeCommitID: "old", CodeStartLine: -2},
	}

	comment.MoveCodeLines(issues_model.CodeLines{CommitID: "new", Start: -2, End: 5}, true)
	moved := ToPullReviewComment(t.Context(), comment, nil)
	assert.EqualValues(t, 5, moved.LineNum)
	assert.EqualValues(t, 5, *moved.Line)
	assert.Equal(t, api.DiffSideRight, moved.Side)
	assert.EqualValues(t, 2, *moved.StartLine)

	comment.MoveCodeLines(issues_model.CodeLines{}, false)
	outdated := ToPullReviewComment(t.Context(), comment, nil)
	assert.Nil(t, outdated.Line)
	assert.Nil(t, outdated.StartLine)

	for _, apiComment := range []*api.PullReviewComment{moved, outdated} {
		assert.Equal(t, api.DiffSideLeft, *apiComment.StartSide)
		assert.Equal(t, "old", apiComment.OrigCommitID)
		assert.EqualValues(t, 3, apiComment.OriginalLine)
		assert.EqualValues(t, 2, *apiComment.OriginalStartLine)
	}
}

func TestPatch2DiffInvalidUTF8(t *testing.T) {
	assert.Equal(t, "@@ -1 +1 @@\n+caf�", patch2diff("diff --git a/a b/a\n@@ -1 +1 @@\n+caf\xe9"))
}
