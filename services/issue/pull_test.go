// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issue

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	org_model "gitea.dev/models/organization"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPullRequestCodeOwnersReview(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: 12})
	require.NoError(t, pr.LoadIssue(t.Context()))
	require.NoError(t, pr.LoadBaseRepo(t.Context()))
	require.NoError(t, pr.Issue.LoadRepo(t.Context()))

	poster := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: pr.Issue.PosterID})
	reviewer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	requestedReviewer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	team := unittest.AssertExistsAndLoadBean(t, &org_model.Team{ID: 2})
	otherOrgTeam := unittest.AssertExistsAndLoadBean(t, &org_model.Team{ID: 5})
	noPullsTeam := unittest.AssertExistsAndLoadBean(t, &org_model.Team{ID: 14})
	require.NoError(t, org_model.AddTeamRepo(t.Context(), noPullsTeam.OrgID, noPullsTeam.ID, pr.Issue.RepoID))
	_, err := db.Exec(t.Context(), "UPDATE team SET authorize = ? WHERE id = ?", perm.AccessModeNone, noPullsTeam.ID)
	require.NoError(t, err)

	rules := []*issues_model.CodeOwnerRule{
		{Users: []*user_model.User{poster, reviewer, requestedReviewer}, Teams: []*org_model.Team{team, otherOrgTeam, noPullsTeam}, ReviewRequest: optional.Some(true)},
		{Users: []*user_model.User{reviewer}, Teams: []*org_model.Team{team}, ReviewRequest: optional.Some(true)},
	}

	removed := []*issues_model.Comment{{AssigneeID: 4, RemovedAssignee: true}, {AssigneeTeamID: 2, RemovedAssignee: true}}
	requestedAgain := slices.Concat(removed, []*issues_model.Comment{{AssigneeID: 4}, {AssigneeTeamID: 2}})
	for _, tc := range []struct {
		name      string
		reviews   []*issues_model.Review
		wantUsers int
		wantTeams int
		comments  []*issues_model.Comment
	}{
		{"new requests", nil, 1, 1, nil},
		{"member approved", []*issues_model.Review{{ReviewerID: 4, Type: issues_model.ReviewTypeApprove}}, 0, 0, nil},
		{"member rejected", []*issues_model.Review{{ReviewerID: 4, Type: issues_model.ReviewTypeReject}}, 0, 0, nil},
		{"member commented", []*issues_model.Review{{ReviewerID: 4, Type: issues_model.ReviewTypeComment}}, 0, 1, nil},
		{"member requested", []*issues_model.Review{{ReviewerID: 4, Type: issues_model.ReviewTypeRequest}}, 0, 1, nil},
		{"non-member approved", []*issues_model.Review{{ReviewerID: 5, Type: issues_model.ReviewTypeApprove}}, 1, 1, nil},
		{"other team reviewed", []*issues_model.Review{{ReviewerTeamID: 1, Type: issues_model.ReviewTypeApprove}}, 1, 1, nil},
		{"member approved then commented", []*issues_model.Review{{ReviewerID: 4, Type: issues_model.ReviewTypeApprove}, {ReviewerID: 4, Type: issues_model.ReviewTypeComment}}, 0, 0, nil},
		{"member approval dismissed", []*issues_model.Review{{ReviewerID: 4, Type: issues_model.ReviewTypeApprove, Dismissed: true}}, 1, 1, nil},
		{"team already requested", []*issues_model.Review{{ReviewerTeamID: 2, Type: issues_model.ReviewTypeRequest}}, 1, 0, nil},
		{"requests removed", nil, 0, 0, removed},
		{"removed requests added again", nil, 1, 1, requestedAgain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, committer, err := db.TxContext(t.Context())
			require.NoError(t, err)
			defer committer.Close()

			for _, review := range tc.reviews {
				review.IssueID = pr.IssueID
				require.NoError(t, db.Insert(ctx, review))
			}
			for _, comment := range tc.comments {
				require.NoError(t, db.Insert(ctx, &issues_model.Comment{
					Type: issues_model.CommentTypeReviewRequest, IssueID: pr.IssueID,
					AssigneeID: comment.AssigneeID, AssigneeTeamID: comment.AssigneeTeamID, RemovedAssignee: comment.RemovedAssignee,
				}))
			}
			before, err := db.GetEngine(ctx).Count(&issues_model.Review{IssueID: pr.IssueID})
			require.NoError(t, err)

			disabled := []*issues_model.CodeOwnerRule{{Users: []*user_model.User{reviewer}, Teams: []*org_model.Team{team}, ReviewRequest: optional.Some(false)}}
			notifiers, err := pullRequestCodeOwnersReview(ctx, pr, disabled)
			require.NoError(t, err)
			assert.Empty(t, notifiers)

			notifiers, err = pullRequestCodeOwnersReview(ctx, pr, rules)
			require.NoError(t, err)

			var users, teams int
			for _, notifier := range notifiers {
				assert.True(t, notifier.IsAdd)
				require.NotNil(t, notifier.Comment)
				require.NotNil(t, notifier.Comment.CommentMetaData)
				assert.Equal(t, issues_model.SpecialDoerNameCodeOwners, notifier.Comment.CommentMetaData.SpecialDoerName)
				if notifier.Reviewer != nil {
					users++
					assert.Equal(t, reviewer, notifier.Reviewer)
					assert.Nil(t, notifier.ReviewTeam)
					assert.Equal(t, reviewer.ID, notifier.Comment.AssigneeID)
				} else {
					teams++
					assert.Equal(t, team, notifier.ReviewTeam)
					assert.Equal(t, team.ID, notifier.Comment.AssigneeTeamID)
				}
			}
			assert.Equal(t, tc.wantUsers, users)
			assert.Equal(t, tc.wantTeams, teams)

			notifiers, err = pullRequestCodeOwnersReview(ctx, pr, rules)
			require.NoError(t, err)
			assert.Empty(t, notifiers)
			after, err := db.GetEngine(ctx).Count(&issues_model.Review{IssueID: pr.IssueID})
			require.NoError(t, err)
			assert.Equal(t, before+int64(tc.wantUsers+tc.wantTeams), after)
		})
	}
}

func TestMatchCodeOwnerRules(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	rules, warnings, _ := issues_model.GetCodeOwnersFromContent(t.Context(), strings.TrimSpace(`
*.md @user1
[Docs] @user5
*.md
README.md @user4
[Docs] @user2
other.md
[Independent] @user1
*.md
`))
	require.Empty(t, warnings)
	for _, tc := range []struct {
		paths    []string
		lineNums []int
	}{
		{[]string{"README.md"}, []int{1, 4, 8}},
		{[]string{"README.md", "guide.md"}, []int{1, 3, 4, 8}},
		{[]string{"other.md"}, []int{1, 6, 8}},
		{[]string{"file.go"}, nil},
	} {
		t.Run(strings.Join(tc.paths, ","), func(t *testing.T) {
			matching, warnings := MatchCodeOwnerRules(rules, tc.paths)
			assert.Empty(t, warnings)
			var lineNums []int
			for _, rule := range matching {
				lineNums = append(lineNums, rule.LineNum)
			}
			assert.Equal(t, tc.lineNums, lineNums)
		})
	}
}

func TestPullRequestCodeOwnersReviewWatch(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: 12})
	require.NoError(t, pr.LoadIssue(t.Context()))
	require.NoError(t, pr.LoadBaseRepo(t.Context()))
	require.NoError(t, pr.Issue.LoadRepo(t.Context()))
	reviewer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	for _, tc := range []struct {
		name                string
		mode                repo_model.WatchMode
		includePullRequests bool
		content             string
		want                bool
	}{
		{"not watching", repo_model.WatchModeNone, true, "*.md @user4", false},
		{"ignoring", repo_model.WatchModeDont, true, "*.md @user4", false},
		{"watching pull requests", repo_model.WatchModeCustom, true, "*.md @user4", true},
		{"not watching pull requests", repo_model.WatchModeCustom, false, "*.md @user4", false},
		{"explicit true without watch", repo_model.WatchModeNone, false, "*.md @user4 ## review-request=true", true},
		{"explicit true overrides opt out", repo_model.WatchModeCustom, false, "*.md @user4 ## review-request=true", true},
		{"explicit false overrides watch", repo_model.WatchModeCustom, true, "*.md @user4 ## review-request=false", false},
		{"explicit true on another rule", repo_model.WatchModeCustom, false, "*.md @user4\n*.js @user4 ## review-request=true", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, committer, err := db.TxContext(t.Context())
			require.NoError(t, err)
			defer committer.Close()
			require.NoError(t, repo_model.WatchRepoWithOptions(ctx, reviewer, pr.BaseRepo, repo_model.WatchOptions{
				Mode: tc.mode, WatchPullRequests: tc.includePullRequests, WatchIssues: true,
			}))
			rules, warnings, _ := issues_model.GetCodeOwnersFromContent(ctx, tc.content)
			require.Empty(t, warnings)
			notifiers, err := pullRequestCodeOwnersReview(ctx, pr, rules)
			require.NoError(t, err)
			if tc.want {
				require.Len(t, notifiers, 1)
				assert.Equal(t, reviewer.ID, notifiers[0].Reviewer.ID)
			} else {
				assert.Empty(t, notifiers)
			}
		})
	}
}

func TestPullRequestCodeOwnersReviewSkipsReviewersWithoutAccess(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	// PR in the private repo org3/repo3
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: 12})
	require.NoError(t, pr.LoadIssue(t.Context()))
	require.NoError(t, pr.LoadBaseRepo(t.Context()))
	require.NoError(t, pr.Issue.LoadRepo(t.Context()))
	require.True(t, pr.BaseRepo.IsPrivate)

	member := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	outsider := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5}) // no access to repo3
	team := unittest.AssertExistsAndLoadBean(t, &org_model.Team{ID: 2})
	teamWithoutRepo := unittest.AssertExistsAndLoadBean(t, &org_model.Team{ID: 12}) // org3 team without repo3

	rules := []*issues_model.CodeOwnerRule{
		{Users: []*user_model.User{member, outsider}, Teams: []*org_model.Team{team, teamWithoutRepo}, ReviewRequest: optional.Some(true)},
	}

	ctx, committer, err := db.TxContext(t.Context())
	require.NoError(t, err)
	defer committer.Close()

	notifiers, err := pullRequestCodeOwnersReview(ctx, pr, rules)
	require.NoError(t, err)

	var userIDs, teamIDs []int64
	for _, notifier := range notifiers {
		if notifier.Reviewer != nil {
			userIDs = append(userIDs, notifier.Reviewer.ID)
		} else {
			teamIDs = append(teamIDs, notifier.ReviewTeam.ID)
		}
	}
	assert.Equal(t, []int64{member.ID}, userIDs)
	assert.Equal(t, []int64{team.ID}, teamIDs)
	has, err := db.GetEngine(ctx).Exist(&issues_model.Review{IssueID: pr.IssueID, ReviewerID: outsider.ID})
	require.NoError(t, err)
	assert.False(t, has)
	has, err = db.GetEngine(ctx).Exist(&issues_model.Review{IssueID: pr.IssueID, ReviewerTeamID: teamWithoutRepo.ID})
	require.NoError(t, err)
	assert.False(t, has)
}

func TestPullRequestCodeOwnersReviewSkipsOrgsAndForeignTeams(t *testing.T) {
	for _, isPrivate := range []bool{true, false} {
		t.Run(fmt.Sprintf("private=%v", isPrivate), func(t *testing.T) {
			require.NoError(t, unittest.PrepareTestDatabase())

			// PR in org3/repo3
			pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: 12})
			require.NoError(t, pr.LoadIssue(t.Context()))
			require.NoError(t, pr.LoadBaseRepo(t.Context()))
			require.NoError(t, pr.Issue.LoadRepo(t.Context()))
			pr.BaseRepo.IsPrivate = isPrivate

			member := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
			ownerOrg := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3})   // org3
			otherOrg := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 6})   // org6
			team := unittest.AssertExistsAndLoadBean(t, &org_model.Team{ID: 2})        // org3 team with repo3
			foreignTeam := unittest.AssertExistsAndLoadBean(t, &org_model.Team{ID: 9}) // org17/review_team

			rules := []*issues_model.CodeOwnerRule{
				{Users: []*user_model.User{member, ownerOrg, otherOrg}, Teams: []*org_model.Team{team, foreignTeam}, ReviewRequest: optional.Some(true)},
			}

			ctx, committer, err := db.TxContext(t.Context())
			require.NoError(t, err)
			defer committer.Close()

			notifiers, err := pullRequestCodeOwnersReview(ctx, pr, rules)
			require.NoError(t, err)

			var userIDs, teamIDs []int64
			for _, notifier := range notifiers {
				if notifier.Reviewer != nil {
					userIDs = append(userIDs, notifier.Reviewer.ID)
				} else {
					teamIDs = append(teamIDs, notifier.ReviewTeam.ID)
				}
			}
			assert.Equal(t, []int64{member.ID}, userIDs)
			assert.Equal(t, []int64{team.ID}, teamIDs)
		})
	}
}
