// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues_test

import (
	"strings"
	"testing"
	"time"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPullRequest(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	t.Run("LoadAttributes", testPullRequestLoadAttributes)
	t.Run("LoadIssue", testPullRequestLoadIssue)
	t.Run("LoadBaseRepo", testPullRequestLoadBaseRepo)
	t.Run("LoadHeadRepo", testPullRequestLoadHeadRepo)
	t.Run("PullRequestsNewest", testPullRequestsNewest)
	t.Run("PullRequestsOldest", testPullRequestsOldest)
	t.Run("GetUnmergedPullRequest", testGetUnmergedPullRequest)
	t.Run("HasUnmergedPullRequestsByHeadInfo", testHasUnmergedPullRequestsByHeadInfo)
	t.Run("GetUnmergedPullRequestsByHeadInfo", testGetUnmergedPullRequestsByHeadInfo)
	t.Run("GetUnmergedPullRequestsByBaseInfo", testGetUnmergedPullRequestsByBaseInfo)
	t.Run("GetPullRequestByIndex", testGetPullRequestByIndex)
	t.Run("GetPullRequestByID", testGetPullRequestByID)
	t.Run("GetPullRequestByIssueID", testGetPullRequestByIssueID)
	t.Run("PullRequest_UpdateCols", testPullRequestUpdateCols)
	t.Run("PullRequest_IsWorkInProgress", testPullRequestIsWorkInProgress)
	t.Run("PullRequest_GetWorkInProgressPrefixWorkInProgress", testPullRequestGetWorkInProgressPrefixWorkInProgress)
	t.Run("DeleteOrphanedObjects", testDeleteOrphanedObjects)
	t.Run("ParseCodeOwnersLine", testParseCodeOwnersLine)
	t.Run("CodeOwnerAbsolutePathPatterns", testCodeOwnerAbsolutePathPatterns)
	t.Run("CodeOwnerPatternMatchTimeout", testCodeOwnerPatternMatchTimeout)
	t.Run("CodeOwnerSectionsAndAnnotations", testCodeOwnerSectionsAndAnnotations)
	t.Run("CodeOwnerLimits", testCodeOwnerLimits)
	t.Run("GetApprovers", testGetApprovers)
	t.Run("GetPullRequestByMergedCommit", testGetPullRequestByMergedCommit)
	t.Run("Migrate_InsertPullRequests", testMigrateInsertPullRequests)
	t.Run("PullRequestsClosedRecentSortType", testPullRequestsClosedRecentSortType)
	t.Run("LoadRequestedReviewers", testLoadRequestedReviewers)
}

func testPullRequestLoadAttributes(t *testing.T) {
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 1})
	assert.NoError(t, pr.LoadAttributes(t.Context()))
	assert.NotNil(t, pr.Merger)
	assert.Equal(t, pr.MergerID, pr.Merger.ID)
}

func testPullRequestLoadIssue(t *testing.T) {
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 1})
	assert.NoError(t, pr.LoadIssue(t.Context()))
	assert.NotNil(t, pr.Issue)
	assert.Equal(t, int64(2), pr.Issue.ID)
	assert.NoError(t, pr.LoadIssue(t.Context()))
	assert.NotNil(t, pr.Issue)
	assert.Equal(t, int64(2), pr.Issue.ID)
}

func testPullRequestLoadBaseRepo(t *testing.T) {
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 1})
	assert.NoError(t, pr.LoadBaseRepo(t.Context()))
	assert.NotNil(t, pr.BaseRepo)
	assert.Equal(t, pr.BaseRepoID, pr.BaseRepo.ID)
	assert.NoError(t, pr.LoadBaseRepo(t.Context()))
	assert.NotNil(t, pr.BaseRepo)
	assert.Equal(t, pr.BaseRepoID, pr.BaseRepo.ID)
}

func testPullRequestLoadHeadRepo(t *testing.T) {
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 1})
	assert.NoError(t, pr.LoadHeadRepo(t.Context()))
	assert.NotNil(t, pr.HeadRepo)
	assert.Equal(t, pr.HeadRepoID, pr.HeadRepo.ID)
}

// TODO TestMerge

// TODO TestNewPullRequest

func testPullRequestsNewest(t *testing.T) {
	prs, count, err := issues_model.PullRequests(t.Context(), 1, &issues_model.PullRequestsOptions{
		ListOptions: db.ListOptions{
			Page: 1,
		},
		IsClosed: optional.Some(false),
		SortType: "newest",
	})
	assert.NoError(t, err)
	assert.EqualValues(t, 3, count)
	if assert.Len(t, prs, 3) {
		assert.EqualValues(t, 5, prs[0].ID)
		assert.EqualValues(t, 2, prs[1].ID)
		assert.EqualValues(t, 1, prs[2].ID)
	}
}

func testPullRequestsClosedRecentSortType(t *testing.T) {
	// Issue ID | Closed At.  | Updated At
	//    2     | 1707270001  | 1707270001
	//    3     | 1707271000  | 1707279999
	//    11    | 1707279999  | 1707275555
	tests := []struct {
		sortType             string
		expectedIssueIDOrder []int64
	}{
		{"recentupdate", []int64{3, 11, 2}},
		{"recentclose", []int64{11, 3, 2}},
	}

	_, err := db.Exec(t.Context(), "UPDATE issue SET closed_unix = 1707270001, updated_unix = 1707270001, is_closed = true WHERE id = 2")
	require.NoError(t, err)
	_, err = db.Exec(t.Context(), "UPDATE issue SET closed_unix = 1707271000, updated_unix = 1707279999, is_closed = true WHERE id = 3")
	require.NoError(t, err)
	_, err = db.Exec(t.Context(), "UPDATE issue SET closed_unix = 1707279999, updated_unix = 1707275555, is_closed = true WHERE id = 11")
	require.NoError(t, err)

	for _, test := range tests {
		t.Run(test.sortType, func(t *testing.T) {
			prs, _, err := issues_model.PullRequests(t.Context(), 1, &issues_model.PullRequestsOptions{
				ListOptions: db.ListOptions{
					Page: 1,
				},
				IsClosed: optional.Some(true),
				SortType: test.sortType,
			})
			require.NoError(t, err)

			if assert.Len(t, prs, len(test.expectedIssueIDOrder)) {
				for i := range test.expectedIssueIDOrder {
					assert.Equal(t, test.expectedIssueIDOrder[i], prs[i].IssueID)
				}
			}
		})
	}
}

func testLoadRequestedReviewers(t *testing.T) {
	pull := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	assert.NoError(t, pull.LoadIssue(t.Context()))
	issue := pull.Issue
	assert.NoError(t, issue.LoadRepo(t.Context()))
	assert.Empty(t, pull.RequestedReviewers)

	user1, err := user_model.GetUserByID(t.Context(), 1)
	assert.NoError(t, err)

	comment, err := issues_model.AddReviewRequest(t.Context(), issue, user1, &user_model.User{}, false)
	assert.NoError(t, err)
	assert.NotNil(t, comment)

	assert.NoError(t, pull.LoadRequestedReviewers(t.Context()))
	assert.Len(t, pull.RequestedReviewers, 6)

	comment, err = issues_model.RemoveReviewRequest(t.Context(), issue, user1, &user_model.User{})
	assert.NoError(t, err)
	assert.NotNil(t, comment)

	pull.RequestedReviewers = nil
	assert.NoError(t, pull.LoadRequestedReviewers(t.Context()))
	assert.Empty(t, pull.RequestedReviewers)

	pull = unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: 20})
	require.NoError(t, pull.LoadIssue(t.Context()))
	require.NoError(t, db.Insert(t.Context(), &issues_model.Review{Type: issues_model.ReviewTypeRequest, IssueID: pull.IssueID, ReviewerTeamID: unittest.NonexistentID}))
	for range 2 {
		require.NoError(t, pull.LoadRequestedReviewersTeams(t.Context()))
		require.Len(t, pull.RequestedReviewersTeams, 1)
		assert.EqualValues(t, 5, pull.RequestedReviewersTeams[0].ID)
	}
}

func testPullRequestsOldest(t *testing.T) {
	prs, count, err := issues_model.PullRequests(t.Context(), 1, &issues_model.PullRequestsOptions{
		ListOptions: db.ListOptions{
			Page: 1,
		},
		IsClosed: optional.Some(false),
		SortType: "oldest",
	})
	assert.NoError(t, err)
	assert.EqualValues(t, 3, count)
	if assert.Len(t, prs, 3) {
		assert.EqualValues(t, 1, prs[0].ID)
		assert.EqualValues(t, 2, prs[1].ID)
		assert.EqualValues(t, 5, prs[2].ID)
	}
}

func testGetUnmergedPullRequest(t *testing.T) {
	pr, err := issues_model.GetUnmergedPullRequest(t.Context(), 1, 1, "branch2", "master", issues_model.PullRequestFlowGithub)
	assert.NoError(t, err)
	assert.Equal(t, int64(2), pr.ID)

	_, err = issues_model.GetUnmergedPullRequest(t.Context(), 1, 9223372036854775807, "branch1", "master", issues_model.PullRequestFlowGithub)
	assert.Error(t, err)
	assert.True(t, issues_model.IsErrPullRequestNotExist(err))
}

func testHasUnmergedPullRequestsByHeadInfo(t *testing.T) {
	exist, err := issues_model.HasUnmergedPullRequestsByHeadInfo(t.Context(), 1, "branch2")
	assert.NoError(t, err)
	assert.True(t, exist)

	exist, err = issues_model.HasUnmergedPullRequestsByHeadInfo(t.Context(), 1, "not_exist_branch")
	assert.NoError(t, err)
	assert.False(t, exist)

	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 3})
	require.NoError(t, db.Insert(t.Context(), &pull_model.MergeQueueEntry{PullID: pr.ID, RepoID: pr.BaseRepoID}))
	assert.ErrorIs(t, issues_model.CheckBranchNotQueuedForMerge(t.Context(), pr.HeadRepoID, pr.HeadBranch), issues_model.ErrQueuedPullHead)
	assert.NoError(t, issues_model.CheckBranchNotQueuedForMerge(t.Context(), pr.BaseRepoID, pr.HeadBranch))
}

func testGetUnmergedPullRequestsByHeadInfo(t *testing.T) {
	prs, err := issues_model.GetUnmergedPullRequestsByHeadInfo(t.Context(), 1, "branch2")
	assert.NoError(t, err)
	assert.Len(t, prs, 1)
	for _, pr := range prs {
		assert.Equal(t, int64(1), pr.HeadRepoID)
		assert.Equal(t, "branch2", pr.HeadBranch)
	}
}

func testGetUnmergedPullRequestsByBaseInfo(t *testing.T) {
	prs, err := issues_model.GetUnmergedPullRequestsByBaseInfo(t.Context(), 1, "master")
	assert.NoError(t, err)
	assert.Len(t, prs, 1)
	pr := prs[0]
	assert.Equal(t, int64(2), pr.ID)
	assert.Equal(t, int64(1), pr.BaseRepoID)
	assert.Equal(t, "master", pr.BaseBranch)
}

func testGetPullRequestByIndex(t *testing.T) {
	pr, err := issues_model.GetPullRequestByIndex(t.Context(), 1, 2)
	assert.NoError(t, err)
	assert.Equal(t, int64(1), pr.BaseRepoID)
	assert.Equal(t, int64(2), pr.Index)

	_, err = issues_model.GetPullRequestByIndex(t.Context(), 9223372036854775807, 9223372036854775807)
	assert.Error(t, err)
	assert.True(t, issues_model.IsErrPullRequestNotExist(err))

	_, err = issues_model.GetPullRequestByIndex(t.Context(), 1, 0)
	assert.Error(t, err)
	assert.True(t, issues_model.IsErrPullRequestNotExist(err))
}

func testGetPullRequestByID(t *testing.T) {
	pr, err := issues_model.GetPullRequestByID(t.Context(), 1)
	assert.NoError(t, err)
	assert.Equal(t, int64(1), pr.ID)
	assert.Equal(t, int64(2), pr.IssueID)

	_, err = issues_model.GetPullRequestByID(t.Context(), 9223372036854775807)
	assert.Error(t, err)
	assert.True(t, issues_model.IsErrPullRequestNotExist(err))
}

func testGetPullRequestByIssueID(t *testing.T) {
	pr, err := issues_model.GetPullRequestByIssueID(t.Context(), 2)
	assert.NoError(t, err)
	assert.Equal(t, int64(2), pr.IssueID)

	_, err = issues_model.GetPullRequestByIssueID(t.Context(), 9223372036854775807)
	assert.Error(t, err)
	assert.True(t, issues_model.IsErrPullRequestNotExist(err))
}

func testPullRequestUpdateCols(t *testing.T) {
	pr := &issues_model.PullRequest{
		ID:         1,
		BaseBranch: "baseBranch",
		HeadBranch: "headBranch",
	}
	assert.NoError(t, pr.UpdateCols(t.Context(), "head_branch"))

	pr = unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 1})
	assert.Equal(t, "master", pr.BaseBranch)
	assert.Equal(t, "headBranch", pr.HeadBranch)
	unittest.CheckConsistencyFor(t, pr)
}

// TODO TestAddTestPullRequestTask

func testPullRequestIsWorkInProgress(t *testing.T) {
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	pr.LoadIssue(t.Context())

	assert.False(t, pr.IsWorkInProgress(t.Context()))

	pr.Issue.Title = "WIP: " + pr.Issue.Title
	assert.True(t, pr.IsWorkInProgress(t.Context()))

	pr.Issue.Title = "[wip]: " + pr.Issue.Title
	assert.True(t, pr.IsWorkInProgress(t.Context()))
}

func testPullRequestGetWorkInProgressPrefixWorkInProgress(t *testing.T) {
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	pr.LoadIssue(t.Context())

	assert.Empty(t, pr.GetWorkInProgressPrefix(t.Context()))

	original := pr.Issue.Title
	pr.Issue.Title = "WIP: " + original
	assert.Equal(t, "WIP:", pr.GetWorkInProgressPrefix(t.Context()))

	pr.Issue.Title = "[wip] " + original
	assert.Equal(t, "[wip]", pr.GetWorkInProgressPrefix(t.Context()))
}

func testDeleteOrphanedObjects(t *testing.T) {
	countBefore, err := db.GetEngine(t.Context()).Count(&issues_model.PullRequest{})
	assert.NoError(t, err)

	_, err = db.GetEngine(t.Context()).Insert(&issues_model.PullRequest{IssueID: 1000}, &issues_model.PullRequest{IssueID: 1001}, &issues_model.PullRequest{IssueID: 1003})
	assert.NoError(t, err)

	orphaned, err := db.CountOrphanedObjects(t.Context(), "pull_request", "issue", "pull_request.issue_id=issue.id")
	assert.NoError(t, err)
	assert.EqualValues(t, 3, orphaned)

	err = db.DeleteOrphanedObjects(t.Context(), "pull_request", "issue", "pull_request.issue_id=issue.id")
	assert.NoError(t, err)

	countAfter, err := db.GetEngine(t.Context()).Count(&issues_model.PullRequest{})
	assert.NoError(t, err)
	assert.Equal(t, countBefore, countAfter)
}

func testParseCodeOwnersLine(t *testing.T) {
	type CodeOwnerTest struct {
		Line   string
		Tokens []string
	}

	given := []CodeOwnerTest{
		{Line: "", Tokens: nil},
		{Line: "# comment", Tokens: nil},
		{Line: "!.* @user1 @org1/team1", Tokens: []string{"!.*", "@user1", "@org1/team1"}},
		{Line: `.*\\.js @user2 #comment`, Tokens: []string{`.*\.js`, "@user2"}},
		{Line: `docs/(aws|google|azure)/[^/]*\\.(md|txt) @org3 @org2/team2`, Tokens: []string{`docs/(aws|google|azure)/[^/]*\.(md|txt)`, "@org3", "@org2/team2"}},
		{Line: `\#path @org3`, Tokens: []string{`#path`, "@org3"}},
		{Line: `path\ with\ spaces/ @org3`, Tokens: []string{`path with spaces/`, "@org3"}},
		{Line: `/docs/.*\\.md @user1`, Tokens: []string{`/docs/.*\.md`, "@user1"}},
		{Line: `!/assets/.*\\.(bin|exe|msi) @user1`, Tokens: []string{`!/assets/.*\.(bin|exe|msi)`, "@user1"}},
	}

	for _, g := range given {
		tokens := issues_model.TokenizeCodeOwnersLine(g.Line)
		assert.Equal(t, g.Tokens, tokens, "Codeowners tokenizer failed: input=%s", g.Line)
	}
}

func testCodeOwnerAbsolutePathPatterns(t *testing.T) {
	type testCase struct {
		content  string
		file     string
		expected bool
	}

	cases := []testCase{
		// Absolute path pattern should match (leading "/" stripped)
		{content: "/README.md @user5\n", file: "README.md", expected: true},
		// Absolute path pattern in subdirectory
		{content: "/docs/.* @user5\n", file: "docs/foo.md", expected: true},
		// Absolute path should not match nested paths it shouldn't
		{content: "/docs/.* @user5\n", file: "other/docs/foo.md", expected: false},
		// Relative path still works
		{content: "README.md @user5\n", file: "README.md", expected: true},
		// Negated absolute path pattern
		{content: "!/.* @user5\n", file: "README.md", expected: false},
	}

	for _, c := range cases {
		rules, _, err := issues_model.GetCodeOwnersFromContent(t.Context(), c.content)
		require.NoError(t, err)
		require.NotEmpty(t, rules)
		rule := rules[0]
		regexpMatched, _ := rule.Rule.MatchString(c.file)
		ruleMatched := regexpMatched == !rule.Negative
		assert.Equal(t, c.expected, ruleMatched, "pattern %q against file %q", c.content, c.file)
	}
}

// testCodeOwnerPatternMatchTimeout ensures user-supplied CODEOWNERS patterns
// cannot stall pull request processing through catastrophic regex backtracking:
// each compiled rule must enforce a bounded match time.
func testCodeOwnerPatternMatchTimeout(t *testing.T) {
	rules, _, err := issues_model.GetCodeOwnersFromContent(t.Context(), "(a+)+ @user5\n")
	require.NoError(t, err)
	require.Len(t, rules, 1)

	maliciousInput := strings.Repeat("a", 30) + "X"
	start := time.Now()
	_, err = rules[0].Rule.MatchString(maliciousInput)
	elapsed := time.Since(start)

	require.Error(t, err, "expected MatchTimeout error on pathological input")
	assert.Less(t, elapsed, time.Second, "match timeout did not bound regex evaluation; took %s", elapsed)
}

func testGetApprovers(t *testing.T) {
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 5})
	// Official reviews are already deduplicated. Allow unofficial reviews
	// to assert that there are no duplicated approvers.
	setting.Repository.PullRequest.DefaultMergeMessageOfficialApproversOnly = false
	approvers := pr.GetApprovers(t.Context())
	expected := "Reviewed-by: User Five <user5@example.com>\nReviewed-by: Org Six <org6@example.com>\n"
	assert.Equal(t, expected, approvers)

	defer test.MockVariableValue(&setting.Repository.PullRequest.DefaultMergeMessageMaxApprovers, 1)()
	approvers = pr.GetApprovers(t.Context())
	assert.Equal(t, "Reviewed-by: User Five <user5@example.com>\n", approvers)
}

func TestGetGrantedApprovalsCount(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: 12})
	rule := &git_model.ProtectedBranch{
		RepoID:                    pr.BaseRepoID,
		EnableApprovalsWhitelist:  true,
		ApprovalsWhitelistTeamIDs: []int64{2},
	}
	require.NoError(t, db.Insert(t.Context(), []*issues_model.Review{
		{IssueID: pr.IssueID, Type: issues_model.ReviewTypeApprove, Official: true, ReviewerID: 4},
		{IssueID: pr.IssueID, Type: issues_model.ReviewTypeApprove, Official: true, OriginalAuthorID: 52},
	}))
	assert.EqualValues(t, 2, issues_model.GetGrantedApprovalsCount(t.Context(), rule, pr))

	rule.ApprovalsWhitelistTeamIDs = nil
	assert.EqualValues(t, 1, issues_model.GetGrantedApprovalsCount(t.Context(), rule, pr))

	rule.EnableApprovalsWhitelist = false
	assert.EqualValues(t, 2, issues_model.GetGrantedApprovalsCount(t.Context(), rule, pr))
}

func TestMergeBlockedByLastPushApproval(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: 12}) // opened by user2
	rule := &git_model.ProtectedBranch{RepoID: pr.BaseRepoID}
	rule.RequireLastPushApproval = true
	assertBlocked := func(expected bool, lastPusherID int64) {
		t.Helper()
		_, err := db.GetEngine(t.Context()).Where("repo_id = ? AND name = ?", pr.HeadRepoID, pr.HeadBranch).Cols("pusher_id").Update(&git_model.Branch{PusherID: lastPusherID})
		require.NoError(t, err)
		assert.Equal(t, expected, issues_model.MergeBlockedByLastPushApproval(t.Context(), rule, pr))
	}

	assertBlocked(true, 2)
	require.NoError(t, db.Insert(t.Context(), &issues_model.Review{IssueID: pr.IssueID, Type: issues_model.ReviewTypeApprove, Official: true, ReviewerID: 4}))
	assertBlocked(false, 2)
	assertBlocked(true, 4)
	assertBlocked(true, user_model.ActionsUserID)
	require.NoError(t, db.Insert(t.Context(), &issues_model.Review{IssueID: pr.IssueID, Type: issues_model.ReviewTypeApprove, Official: true, ReviewerID: 1}))
	assertBlocked(false, user_model.ActionsUserID)

	pr.Flow = issues_model.PullRequestFlowAGit
	assertBlocked(false, 4)
	require.NoError(t, issues_model.MarkReviewsAsStale(t.Context(), pr.IssueID))
	assertBlocked(true, 4)

	rule.RequireLastPushApproval = false
	assertBlocked(false, 4)
}

func testGetPullRequestByMergedCommit(t *testing.T) {
	pr, err := issues_model.GetPullRequestByMergedCommit(t.Context(), 1, "1a8823cd1a9549fde083f992f6b9b87a7ab74fb3")
	assert.NoError(t, err)
	assert.EqualValues(t, 1, pr.ID)

	_, err = issues_model.GetPullRequestByMergedCommit(t.Context(), 0, "1a8823cd1a9549fde083f992f6b9b87a7ab74fb3")
	assert.ErrorAs(t, err, &issues_model.ErrPullRequestNotExist{})
	_, err = issues_model.GetPullRequestByMergedCommit(t.Context(), 1, "")
	assert.ErrorAs(t, err, &issues_model.ErrPullRequestNotExist{})
}

func testMigrateInsertPullRequests(t *testing.T) {
	reponame := "repo1"
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{Name: reponame})
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})

	i := &issues_model.Issue{
		RepoID:   repo.ID,
		Repo:     repo,
		Title:    "title1",
		Content:  "issuecontent1",
		IsPull:   true,
		PosterID: owner.ID,
		Poster:   owner,
	}

	p := &issues_model.PullRequest{
		Issue: i,
	}

	err := issues_model.InsertPullRequests(t.Context(), p)
	assert.NoError(t, err)

	_ = unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: i.ID})

	unittest.CheckConsistencyFor(t, &issues_model.Issue{}, &issues_model.PullRequest{})
}

func testCodeOwnerSectionsAndAnnotations(t *testing.T) {
	rules, warnings, err := issues_model.GetCodeOwnersFromContent(t.Context(), "*.js @user5\n[Docs] @user1\n*.md\n")
	require.NoError(t, err)
	require.Empty(t, warnings)
	require.Len(t, rules, 2)
	for _, rule := range rules {
		assert.False(t, rule.ReviewRequest.Has())
	}

	rules, warnings, err = issues_model.GetCodeOwnersFromContent(t.Context(), `## review-request=false # global
*.js @user5 ## review-request=true # line
[Documentation] @user1 ## review-request=true # section
*.md
/docs/* @user5 ## review-request=false
[Other Section] @user5
*.txt
`)
	require.NoError(t, err)
	match := func(rule *issues_model.CodeOwnerRule, path string) bool {
		v, _ := rule.Rule.MatchString(path)
		return v
	}
	require.Empty(t, warnings)
	require.Len(t, rules, 4)
	assert.True(t, rules[0].ReviewRequest.Value())
	assert.True(t, match(rules[0], "src/app.js"))
	assert.False(t, match(rules[0], "appXjs"))
	assert.Equal(t, "Documentation", rules[1].Section)
	assert.Equal(t, "user1", rules[1].Users[0].Name)
	assert.True(t, rules[1].ReviewRequest.Value())
	assert.Equal(t, "user5", rules[2].Users[0].Name)
	assert.False(t, rules[2].ReviewRequest.Value())
	assert.True(t, match(rules[2], "docs/guide.md"))
	assert.False(t, match(rules[2], "other/docs/guide.md"))
	assert.False(t, rules[3].ReviewRequest.Value())

	rules, warnings, err = issues_model.GetCodeOwnersFromContent(t.Context(), "*.js @user5 ## review-request=invalid\n*[ @user5\n")
	require.NoError(t, err)
	require.Len(t, rules, 1)
	assert.False(t, rules[0].ReviewRequest.Has())
	require.Len(t, warnings, 2)

	rules, warnings, err = issues_model.GetCodeOwnersFromContent(t.Context(), `file\#name @user5 ## review-request=false`)
	require.NoError(t, err)
	require.Empty(t, warnings)
	require.Len(t, rules, 1)
	assert.True(t, match(rules[0], "file#name"))
	assert.False(t, rules[0].ReviewRequest.Value())
}

func testCodeOwnerLimits(t *testing.T) {
	rules, _, err := issues_model.GetCodeOwnersFromContent(t.Context(), "*.go @user5\n[section]"+strings.Repeat(" @user1", 1001)+"\n"+strings.Repeat("*.md\n", 100))
	require.ErrorIs(t, err, util.ErrUnprocessableContent)
	assert.Empty(t, rules)
	_, _, err = issues_model.GetCodeOwnersFromContent(t.Context(), strings.Repeat("("+strings.Repeat("a|", 4095)+"a) @user5\n", 16))
	require.ErrorContains(t, err, "too many long patterns up to line 16")

	rules, warnings, err := issues_model.GetCodeOwnersFromContent(t.Context(), "*.go"+strings.Repeat(" @missing", 101)+" @User5 @org3 @ORG3/team1 @org3/Team1 @user2/team1")
	require.NoError(t, err)
	assert.Len(t, warnings, 100)
	require.Len(t, rules, 1)
	assert.Len(t, rules[0].Users, 2)
	assert.Len(t, rules[0].Teams, 1)
}
