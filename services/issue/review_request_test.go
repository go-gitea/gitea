// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issue

import (
	"testing"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReviewRequestRetractOwnApproval(t *testing.T) {
	for _, tc := range []struct {
		name       string
		reviewType issues_model.ReviewType
		archived   bool
		allowed    bool
	}{
		{"approval", issues_model.ReviewTypeApprove, false, true},
		{"comment", issues_model.ReviewTypeComment, false, false},
		{"archived repository", issues_model.ReviewTypeApprove, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, unittest.PrepareTestDatabase())

			pull := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: 2})
			pull.HasMerged = false
			require.NoError(t, pull.UpdateCols(t.Context(), "has_merged"))
			issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 2})
			require.NoError(t, issue.LoadRepo(t.Context()))
			require.NoError(t, issue.Repo.LoadOwner(t.Context()))
			reviewer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})

			review, _, err := issues_model.SubmitReview(t.Context(), reviewer, issue, tc.reviewType, "review", "", false, nil)
			require.NoError(t, err)
			assert.False(t, review.Official)
			issue.Repo.IsArchived = tc.archived

			_, err = ReviewRequest(t.Context(), issue, reviewer, nil, reviewer, true)
			if !tc.allowed {
				assert.True(t, issues_model.IsErrNotValidReviewRequest(err))
				return
			}
			require.NoError(t, err)

			review, err = issues_model.GetReviewByIssueIDAndUserID(t.Context(), issue.ID, reviewer.ID)
			require.NoError(t, err)
			assert.Equal(t, issues_model.ReviewTypeRequest, review.Type)
			assert.False(t, review.Official)
		})
	}
}

func TestReviewRequestByActionsUser(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 2})
	require.NoError(t, issue.LoadRepo(t.Context()))
	require.NoError(t, issue.Repo.LoadOwner(t.Context()))
	issue.PosterID = user_model.ActionsUserID // opened by another job
	reviewer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
	_, _, err := issues_model.SubmitReview(t.Context(), reviewer, issue, issues_model.ReviewTypeComment, "review", "", false, nil)
	require.NoError(t, err)

	var permission access_model.Permission
	permission.SetUnitsWithDefaultAccessMode([]*repo_model.RepoUnit{{Type: unit.TypePullRequests}}, perm.AccessModeRead)
	_, err = ReviewRequest(t.Context(), issue, user_model.NewActionsUser(), &permission, reviewer, true)
	assert.True(t, issues_model.IsErrNotValidReviewRequest(err))

	permission.SetUnitsWithDefaultAccessMode([]*repo_model.RepoUnit{{Type: unit.TypePullRequests}}, perm.AccessModeWrite)
	_, err = ReviewRequest(t.Context(), issue, user_model.NewActionsUser(), &permission, reviewer, true)
	require.NoError(t, err)
}

func TestTeamReviewRequiresPullAccess(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: 22})
	require.NoError(t, pr.LoadIssue(ctx))
	require.NoError(t, pr.Issue.LoadRepo(ctx))
	require.NoError(t, pr.Issue.LoadPoster(ctx))
	require.NoError(t, pr.LoadBaseRepo(ctx))
	require.False(t, pr.BaseRepo.IsPrivate)

	owners := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 21})
	issuesOnly := &organization.Team{OrgID: pr.BaseRepo.OwnerID, Name: "issues"}
	require.NoError(t, db.Insert(ctx, issuesOnly))
	require.NoError(t, organization.AddTeamRepo(ctx, issuesOnly.OrgID, issuesOnly.ID, pr.BaseRepoID))
	require.NoError(t, db.Insert(ctx, &organization.TeamUnit{TeamID: issuesOnly.ID, Type: unit.TypeIssues, AccessMode: perm.AccessModeRead}))
	teams := []*organization.Team{owners, issuesOnly}

	err := CheckReviewerTeams(ctx, pr.Issue, pr.Issue.Poster, teams...)
	assert.True(t, issues_model.IsErrNotValidReviewRequest(err))

	notifiers, err := pullRequestCodeOwnersReview(ctx, pr, []*issues_model.CodeOwnerRule{{Teams: teams}})
	require.NoError(t, err)
	require.Len(t, notifiers, 1)
	assert.Equal(t, owners, notifiers[0].ReviewTeam)
	unittest.AssertNotExistsBean(t, &issues_model.Review{IssueID: pr.IssueID, ReviewerTeamID: issuesOnly.ID})
}
