// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues_test

import (
	"strconv"
	"testing"
	"time"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	project_model "gitea.dev/models/project"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateComment(t *testing.T) {
	prepareErr := unittest.PrepareTestDatabase()

	t.Run("LoadAssigneeUserAndTeam_DeletedTeamBecomesGhostTeam", func(t *testing.T) {
		assert.NoError(t, prepareErr)

		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 15})
		comment := &issues_model.Comment{
			Type:           issues_model.CommentTypeAssignees,
			IssueID:        issue.ID,
			AssigneeTeamID: 999999, // non-existing team ID
		}
		assert.NoError(t, comment.LoadAssigneeUserAndTeam(t.Context()))
		assert.NotNil(t, comment.AssigneeTeam)
		assert.EqualValues(t, -1, comment.AssigneeTeam.ID)
	})

	t.Run("CommentListLoadAttributesMixedAssignees", func(t *testing.T) {
		require.NoError(t, prepareErr)

		first := &issues_model.Comment{
			ID: 1, PosterID: 1, IssueID: 1, LabelID: 1, MilestoneID: 1, OldMilestoneID: 1, AssigneeID: 1, DependentIssueID: 2,
		}
		last := &issues_model.Comment{
			ID: 2, PosterID: 2, IssueID: 4, LabelID: 2, MilestoneID: 3, OldMilestoneID: 3, AssigneeID: 2, DependentIssueID: 1,
		}
		comments := issues_model.CommentList{
			{AssigneeTeamID: 8},
			{AssigneeID: 999999},
			first,
		}
		for i := range db.DefaultMaxInSize {
			id := unittest.NonexistentID - int64(i)
			comments = append(comments, &issues_model.Comment{
				ID: id, PosterID: id, IssueID: id, LabelID: id, MilestoneID: id, OldMilestoneID: id, AssigneeID: id, DependentIssueID: id,
			})
		}
		comments = append(comments, last)

		require.NoError(t, comments.LoadAttributes(t.Context()))
		assert.Nil(t, comments[0].Assignee)
		assert.Zero(t, comments[0].AssigneeID)
		assert.Equal(t, user_model.GhostUserID, comments[1].AssigneeID)
		assert.Equal(t, user_model.GhostUserID, comments[1].Assignee.ID)
		for _, comment := range []*issues_model.Comment{first, last} {
			require.NotNil(t, comment.Poster)
			assert.Equal(t, comment.PosterID, comment.Poster.ID)
			require.NotNil(t, comment.Issue)
			assert.Equal(t, comment.IssueID, comment.Issue.ID)
			require.NotNil(t, comment.Label)
			assert.Equal(t, comment.LabelID, comment.Label.ID)
			require.NotNil(t, comment.Milestone)
			assert.Equal(t, comment.MilestoneID, comment.Milestone.ID)
			require.NotNil(t, comment.OldMilestone)
			assert.Equal(t, comment.OldMilestoneID, comment.OldMilestone.ID)
			require.NotNil(t, comment.Assignee)
			assert.Equal(t, comment.AssigneeID, comment.Assignee.ID)
			require.NotNil(t, comment.DependentIssue)
			assert.Equal(t, comment.DependentIssueID, comment.DependentIssue.ID)
			require.NotNil(t, comment.DependentIssue.Repo)
			assert.Equal(t, comment.DependentIssue.RepoID, comment.DependentIssue.Repo.ID)
			require.Len(t, comment.Attachments, 2)
			for _, attachment := range comment.Attachments {
				assert.Equal(t, comment.ID, attachment.CommentID)
			}
		}
		missing := comments[3]
		assert.Equal(t, user_model.GhostUserID, missing.Poster.ID)
		assert.Equal(t, user_model.GhostUserID, missing.Assignee.ID)
		assert.Nil(t, missing.Issue)
		assert.Nil(t, missing.Label)
		assert.Nil(t, missing.Milestone)
		assert.Nil(t, missing.OldMilestone)
		assert.Nil(t, missing.DependentIssue)
		assert.Empty(t, missing.Attachments)
	})

	t.Run("FetchCodeComments", func(t *testing.T) {
		assert.NoError(t, prepareErr)

		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 2})
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
		res, err := issues_model.FetchCodeComments(t.Context(), issue, user, false)
		assert.NoError(t, err)
		assert.Contains(t, res, "README.md")
		assert.Contains(t, res["README.md"], int64(4))
		assert.Len(t, res["README.md"][4], 1)
		assert.Equal(t, int64(4), res["README.md"][4][0].ID)

		user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		res, err = issues_model.FetchCodeComments(t.Context(), issue, user2, false)
		assert.NoError(t, err)
		assert.Len(t, res, 1)
	})

	t.Run("UpdateCommentAttachment", func(t *testing.T) {
		assert.NoError(t, prepareErr)

		comment := unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{ID: 1})
		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: comment.IssueID})
		attachment := repo_model.Attachment{
			RepoID: issue.RepoID, // must match the comment's repo, else the cross-repo guard rejects it
			Name:   "test.txt",
		}
		assert.NoError(t, db.Insert(t.Context(), &attachment))

		err := issues_model.UpdateCommentAttachments(t.Context(), comment, []string{attachment.UUID})
		assert.NoError(t, err)

		attachment2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Attachment{ID: attachment.ID})
		assert.Equal(t, attachment.Name, attachment2.Name)
		assert.Equal(t, comment.ID, attachment2.CommentID)
		assert.Equal(t, comment.IssueID, attachment2.IssueID)
	})

	t.Run("UpdateIssueNumComments", func(t *testing.T) {
		assert.NoError(t, prepareErr)
		issue2 := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 2})

		assert.NoError(t, issues_model.UpdateIssueNumComments(t.Context(), issue2.ID))
		issue2 = unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 2})
		assert.Equal(t, 1, issue2.NumComments)
	})

	t.Run("CreateComment", func(t *testing.T) {
		assert.NoError(t, prepareErr)

		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{})
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: issue.RepoID})
		doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})

		now := time.Now().Unix()
		comment, err := issues_model.CreateComment(t.Context(), &issues_model.CreateCommentOptions{
			Type:    issues_model.CommentTypeComment,
			Doer:    doer,
			Repo:    repo,
			Issue:   issue,
			Content: "Hello",
		})
		assert.NoError(t, err)
		then := time.Now().Unix()

		assert.Equal(t, issues_model.CommentTypeComment, comment.Type)
		assert.Equal(t, "Hello", comment.Content)
		assert.Equal(t, issue.ID, comment.IssueID)
		assert.Equal(t, doer.ID, comment.PosterID)
		unittest.AssertInt64InRange(t, now, then, int64(comment.CreatedUnix))
		unittest.AssertExistsAndLoadBean(t, comment) // assert actually added to DB

		updatedIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: issue.ID})
		unittest.AssertInt64InRange(t, now, then, int64(updatedIssue.UpdatedUnix))
		assert.Nil(t, comment.CommentMetaData)

		ctx := issues_model.WithProjectWorkflow(t.Context(), project_model.WorkflowEventItemClosed)
		comment, err = issues_model.CreateComment(ctx, &issues_model.CreateCommentOptions{
			Type:               issues_model.CommentTypeProjectColumn,
			Doer:               doer,
			Repo:               repo,
			Issue:              issue,
			ProjectColumnID:    5,
			ProjectColumnTitle: "Done",
			ProjectTitle:       "Board",
		})
		require.NoError(t, err)
		assert.Equal(t, &issues_model.CommentMetaData{
			ProjectColumnID:      5,
			ProjectColumnTitle:   "Done",
			ProjectTitle:         "Board",
			ProjectWorkflowEvent: project_model.WorkflowEventItemClosed,
			SpecialDoerName:      issues_model.SpecialDoerNameProjectWorkflow,
		}, unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{ID: comment.ID}).CommentMetaData)
	})

	t.Run("CommitComment", func(t *testing.T) {
		require.NoError(t, prepareErr)

		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		const sha = "sha"

		comment := &issues_model.Comment{PosterID: 2, TreePath: "README.md", Line: 1}
		require.NoError(t, issues_model.CreateCommitComment(t.Context(), repo.ID, sha, comment, nil))
		require.NoError(t, issues_model.CreateCommitComment(t.Context(), repo.ID, "other", &issues_model.Comment{}, nil))
		require.NoError(t, issues_model.CreateCommitComment(t.Context(), 2, sha, &issues_model.Comment{}, nil))

		commitSHAs := make([]string, db.DefaultMaxInSize+1)
		for index := range commitSHAs {
			commitSHAs[index] = strconv.Itoa(index)
		}
		commitSHAs[0], commitSHAs[len(commitSHAs)-1] = sha, "other"
		counts, err := issues_model.CountCommitComments(t.Context(), repo.ID, commitSHAs)
		require.NoError(t, err)
		assert.Equal(t, map[string]int64{sha: 1, "other": 1}, counts)

		comments, err := issues_model.FetchCommitCodeComments(t.Context(), repo, sha)
		require.NoError(t, err)
		require.Len(t, comments, 1)
		require.Len(t, comments["README.md"][1], 1)
		assert.Equal(t, comment.ID, comments["README.md"][1][0].ID)
		assert.Equal(t, issues_model.CommentTypeCommitComment, comments["README.md"][1][0].Type)
		assert.Zero(t, comments["README.md"][1][0].IssueID)
		posterIDs, err := issues_model.GetCommitCommentPosterIDs(t.Context(), repo.ID, sha)
		require.NoError(t, err)
		assert.Equal(t, []int64{2}, posterIDs)

		_, err = issues_model.GetRepoCommentByID(t.Context(), 2, comment.ID)
		assert.True(t, issues_model.IsErrCommentNotExist(err))

		comment, err = issues_model.GetRepoCommentByID(t.Context(), repo.ID, comment.ID)
		require.NoError(t, err)
		require.NoError(t, issues_model.DeleteComment(t.Context(), comment))
		unittest.AssertNotExistsBean(t, &issues_model.Comment{ID: comment.ID})
		unittest.AssertCount(t, &issues_model.CommitComment{CommentID: comment.ID}, 0)

		require.NoError(t, issues_model.DeleteCommitCommentsByRepoID(t.Context(), repo.ID))
		unittest.AssertCount(t, &issues_model.Comment{Type: issues_model.CommentTypeCommitComment}, 1)
		unittest.AssertCount(t, &issues_model.CommitComment{RepoID: repo.ID}, 0)
		unittest.AssertCount(t, &issues_model.CommitComment{RepoID: 2}, 1)
	})
}

func TestAsCommentType(t *testing.T) {
	assert.Equal(t, issues_model.CommentTypeComment, issues_model.CommentType(0))
	assert.Equal(t, issues_model.CommentTypeUndefined, issues_model.AsCommentType(""))
	assert.Equal(t, issues_model.CommentTypeUndefined, issues_model.AsCommentType("nonsense"))
	assert.Equal(t, issues_model.CommentTypeComment, issues_model.AsCommentType("comment"))
	assert.Equal(t, issues_model.CommentTypePRUnScheduledToAutoMerge, issues_model.AsCommentType("pull_cancel_scheduled_merge"))
}

func TestMigrate_InsertIssueComments(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
	_ = issue.LoadRepo(t.Context())
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: issue.Repo.OwnerID})
	reaction := &issues_model.Reaction{
		Type:   "heart",
		UserID: owner.ID,
	}

	comment := &issues_model.Comment{
		PosterID:  owner.ID,
		Poster:    owner,
		IssueID:   issue.ID,
		Issue:     issue,
		Reactions: []*issues_model.Reaction{reaction},
	}

	err := issues_model.InsertIssueComments(t.Context(), []*issues_model.Comment{comment})
	assert.NoError(t, err)

	issueModified := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
	assert.Equal(t, issue.NumComments+1, issueModified.NumComments)

	unittest.CheckConsistencyFor(t, &issues_model.Issue{})
}
