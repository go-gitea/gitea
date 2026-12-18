// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package feed

import (
	"strconv"
	"strings"
	"testing"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/json"
	"gitea.dev/modules/repository"
	"gitea.dev/modules/setting"

	_ "gitea.dev/models"
	_ "gitea.dev/models/actions"

	"github.com/stretchr/testify/assert"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}

func TestRenameRepoAction(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerID: user.ID})
	repo.Owner = user

	oldRepoName := repo.Name
	const newRepoName = "newRepoName"
	repo.Name = newRepoName
	repo.LowerName = strings.ToLower(newRepoName)

	actionBean := &activities_model.Action{
		OpType:    activities_model.ActionRenameRepo,
		ActUserID: user.ID,
		ActUser:   user,
		RepoID:    repo.ID,
		Repo:      repo,
		IsPrivate: repo.IsPrivate,
		Content:   oldRepoName,
	}
	unittest.AssertNotExistsBean(t, actionBean)

	NewNotifier().RenameRepository(t.Context(), user, repo, oldRepoName)

	unittest.AssertExistsAndLoadBean(t, actionBean)
	unittest.CheckConsistencyFor(t, &activities_model.Action{})
}

func TestNewReleaseActionCreditsDoer(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	rel := unittest.AssertExistsAndLoadBean(t, &repo_model.Release{ID: 1})
	NewNotifier().NewRelease(t.Context(), doer, rel)

	unittest.AssertExistsAndLoadBean(t, &activities_model.Action{OpType: activities_model.ActionPublishRelease, ActUserID: doer.ID, RepoID: rel.RepoID})
}

func TestPushCommitsActionLimitsFeedCommits(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	pusher := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	commits := repository.NewPushCommits()
	for i := range setting.UI.FeedMaxCommitNum + 2 {
		commits.Commits = append(commits.Commits, &repository.PushCommit{Sha1: strconv.Itoa(i)})
	}
	commits.Len = len(commits.Commits)
	refName := git.RefNameFromBranch("feed-limit")

	NewNotifier().PushCommits(t.Context(), pusher, repo, &repository.PushUpdateOptions{RefFullName: refName}, commits)

	assert.Len(t, commits.Commits, setting.UI.FeedMaxCommitNum+2) // shared with other notifiers like webhooks
	action := unittest.AssertExistsAndLoadBean(t, &activities_model.Action{OpType: activities_model.ActionCommitRepo, RepoID: repo.ID, RefName: refName.String()})
	var stored repository.PushCommits
	assert.NoError(t, json.Unmarshal([]byte(action.Content), &stored))
	assert.Len(t, stored.Commits, setting.UI.FeedMaxCommitNum)
	assert.Equal(t, setting.UI.FeedMaxCommitNum+2, stored.Len)
}

func TestPullRequestReviewActionExcerpts(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
	issue.Repo = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: issue.RepoID})
	codeComment := &issues_model.Comment{Type: issues_model.CommentTypeCode, PosterID: doer.ID, IssueID: issue.ID, Content: "```suggestion\n" + strings.Repeat("x", 300) + "\n```\nexplanation [link](https://example.com/" + strings.Repeat("x", 300) + ")"}
	reviewComment := &issues_model.Comment{Type: issues_model.CommentTypeReview, PosterID: doer.ID, IssueID: issue.ID, Content: "![image](image.png)\n\n**summary**\nmore"}
	assert.NoError(t, db.Insert(t.Context(), codeComment, reviewComment))

	NewNotifier().PullRequestReview(t.Context(), nil, &issues_model.Review{
		Type: issues_model.ReviewTypeApprove, Reviewer: doer, ReviewerID: doer.ID, Issue: issue, IssueID: issue.ID,
		CodeComments: issues_model.CodeComments{"file.txt": {1: {codeComment}}},
	}, reviewComment, nil)

	unittest.AssertExistsAndLoadBean(t, &activities_model.Action{OpType: activities_model.ActionCommentPull, CommentID: codeComment.ID, Content: "1|explanation…"})
	unittest.AssertExistsAndLoadBean(t, &activities_model.Action{OpType: activities_model.ActionApprovePullRequest, CommentID: reviewComment.ID, Content: "1|**summary**\nmore"})
}

func TestPullReviewDismissAction(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	review := unittest.AssertExistsAndLoadBean(t, &issues_model.Review{ID: 1})
	assert.NoError(t, review.LoadIssue(t.Context()))
	assert.NoError(t, review.Issue.LoadRepo(t.Context()))
	comment := &issues_model.Comment{ID: 1000, Content: "outdated"}

	NewNotifier().PullReviewDismiss(t.Context(), doer, review, comment)

	unittest.AssertExistsAndLoadBean(t, &activities_model.Action{OpType: activities_model.ActionPullReviewDismissed, ActUserID: doer.ID, CommentID: comment.ID, Content: "2|user1|outdated"})
}
