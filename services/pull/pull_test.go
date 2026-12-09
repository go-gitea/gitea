// Copyright 2019 The Gitea Authors.
// All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TODO TestPullRequest_PushToBaseRepo

func TestPullRequest_FormatSquashMergeCommitMessages(t *testing.T) {
	oldest := &git.Commit{CommitMessage: git.CommitMessage{MessageRaw: "commit msg 1"}}
	newest := &git.Commit{CommitMessage: git.CommitMessage{MessageRaw: "commit msg 2\n\nCommit description."}}

	defer test.MockVariableValue(&setting.Repository.PullRequest.DefaultMergeMessageSize, 0)()

	assert.Equal(t, "* commit msg 1\n\n* commit msg 2\n\nCommit description.\n\n", formatSquashMergeCommitMessages([]*git.Commit{newest, oldest}))

	utf8Msg := &git.Commit{CommitMessage: git.CommitMessage{MessageRaw: "🌞"}}
	setting.Repository.PullRequest.DefaultMergeMessageSize = 3
	assert.Equal(t, "* ...\n\n", formatSquashMergeCommitMessages([]*git.Commit{utf8Msg}))
	setting.Repository.PullRequest.DefaultMergeMessageSize = 4
	assert.Equal(t, "* ...\n\n", formatSquashMergeCommitMessages([]*git.Commit{utf8Msg}))
	setting.Repository.PullRequest.DefaultMergeMessageSize = 5
	assert.Equal(t, "* ...\n\n", formatSquashMergeCommitMessages([]*git.Commit{utf8Msg}))
	setting.Repository.PullRequest.DefaultMergeMessageSize = 6
	assert.Equal(t, "* 🌞\n\n", formatSquashMergeCommitMessages([]*git.Commit{utf8Msg}))
}

func TestPullRequest_GetDefaultMergeMessage_InternalTracker(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})

	assert.NoError(t, pr.LoadBaseRepo(t.Context()))
	gitRepo, err := git.OpenRepository(t.Context(), pr.BaseRepo)
	assert.NoError(t, err)
	defer gitRepo.Close()

	mergeMessage, _, err := GetDefaultMergeMessage(t.Context(), gitRepo, pr, "")
	assert.NoError(t, err)
	assert.Equal(t, "Merge pull request 'issue3' (#3) from branch2 into master", mergeMessage)

	pr.BaseRepoID = 1
	pr.HeadRepoID = 2
	mergeMessage, _, err = GetDefaultMergeMessage(t.Context(), gitRepo, pr, "")
	assert.NoError(t, err)
	assert.Equal(t, "Merge pull request 'issue3' (#3) from user2/repo1:branch2 into master", mergeMessage)
}

func TestPullRequest_GetDefaultMergeMessage_ExternalTracker(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	externalTracker := repo_model.RepoUnit{
		Type: unit.TypeExternalTracker,
		Config: &repo_model.ExternalTrackerConfig{
			ExternalTrackerFormat: "https://someurl.com/{user}/{repo}/{issue}",
		},
	}
	baseRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	baseRepo.Units = []*repo_model.RepoUnit{&externalTracker}

	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2, BaseRepo: baseRepo})

	assert.NoError(t, pr.LoadBaseRepo(t.Context()))
	gitRepo, err := git.OpenRepository(t.Context(), pr.BaseRepo)
	assert.NoError(t, err)
	defer gitRepo.Close()

	mergeMessage, _, err := GetDefaultMergeMessage(t.Context(), gitRepo, pr, "")
	assert.NoError(t, err)

	assert.Equal(t, "Merge pull request 'issue3' (!3) from branch2 into master", mergeMessage)

	pr.BaseRepoID = 1
	pr.HeadRepoID = 2
	pr.BaseRepo = nil
	pr.HeadRepo = nil
	mergeMessage, _, err = GetDefaultMergeMessage(t.Context(), gitRepo, pr, "")
	assert.NoError(t, err)

	assert.Equal(t, "Merge pull request 'issue3' (#3) from user2/repo2:branch2 into master", mergeMessage)
}

func TestBuildSquashMergeCommitMessages(t *testing.T) {
	cases := []struct {
		msg       string
		coAuthors []string
		expected  string
	}{
		{"", []string{"the-user"}, "Co-authored-by: the-user\n"},
		{"title", nil, "title"},
		{"title", []string{"the-user"}, "title\n\n---------\n\nCo-authored-by: the-user\n"},
		{"title\n\n", []string{"the-user"}, "title\n\n---------\n\nCo-authored-by: the-user\n"},
		{"title\n\nKey: val", []string{"the-user"}, "title\n\nKey: val\nCo-authored-by: the-user\n"},
		{"title\n\n----\nKey: val", []string{"the-user"}, "title\n\n----\nKey: val\nCo-authored-by: the-user\n"},
		{"title\n\n----\nKey: val\n\n", []string{"the-user"}, "title\n\n----\nKey: val\nCo-authored-by: the-user\n"},

		{"title\n\nbody", nil, "title\n\nbody"},
		{"title\n\nbody", []string{"the-user"}, "title\n\nbody\n\n---------\n\nCo-authored-by: the-user\n"},
		{"title\n\nbody\n\nKey: val", []string{"the-user"}, "title\n\nbody\n\nKey: val\nCo-authored-by: the-user\n"},
		{"title\n\nbody\n\n----\nKey: val", []string{"the-user"}, "title\n\nbody\n\n----\nKey: val\nCo-authored-by: the-user\n"},
	}
	for _, c := range cases {
		msg := buildSquashMergeCommitMessages(c.msg, c.coAuthors)
		assert.Equal(t, c.expected, msg, "msg: %s", c.msg)
	}
}

func TestStaleReviews(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&AddPullRequestToCheckQueue, func(_prID int64) {})()

	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	const refPrefix = "refs/heads/stale-reviews-"
	var stdin strings.Builder
	commit := func(branch, parents, content string) {
		fmt.Fprintf(&stdin, "commit %s%s\ncommitter Test <test@example.com> 0 +0000\ndata %d\n%s\n%sM 100644 inline file.txt\ndata %d\n%s\n",
			refPrefix, branch, len(branch), branch, parents, len(content), content)
	}
	twoParents := "from " + refPrefix + "left\nmerge " + refPrefix + "right\n"
	commit("fork", "from refs/heads/master\n", "1\n2\n3\n4\n5\n")
	commit("old", "from "+refPrefix+"fork\n", "1\n2\n3\n4\n5 head\n")
	commit("left", "from "+refPrefix+"fork\n", "1 base\n2\n3\n4\n5\n")
	commit("right", "from "+refPrefix+"fork\n", "1 base\n2\n3\n4\n5\n")
	commit("base", twoParents, "1 base\n2\n3\n4\n5\n")
	commit("reworded", "from "+refPrefix+"fork\n", "1\n2\n3\n4\n5 head\n")
	commit("rebased", "from "+refPrefix+"base\n", "1 base\n2\n3\n4\n5 head\n")
	commit("base-change-dropped", "from "+refPrefix+"base\n", "1\n2\n3\n4\n5 head\n")
	commit("merge-base-moved-back", "from refs/heads/master\n", "1\n2\n3\n4\n5 head\n")
	commit("two-merge-bases", twoParents, "1 base\n2\n3\n4\n5 head\n")
	commit("unrelated", "", "unrelated\n")
	require.NoError(t, gitcmd.NewCommand("fast-import").WithRepo(repo).WithStdinBytes(stdin.String()).RunWithStderr(ctx))
	commitID := func(branch string) string {
		id, err := git.GetFullCommitID(ctx, repo, refPrefix+branch)
		require.NoError(t, err)
		return id
	}
	oldCommitID := commitID("old")

	for _, mergeTree := range slices.Compact([]bool{git.DefaultFeatures().SupportGitMergeTree, false}) {
		t.Run(fmt.Sprintf("mergeTree=%v", mergeTree), func(t *testing.T) {
			defer test.MockVariableValue(&git.DefaultFeatures().SupportGitMergeTree, mergeTree)()
			for _, tc := range []struct {
				head    string
				changed bool
			}{
				{"reworded", false},
				{"rebased", !mergeTree},
				{"base-change-dropped", true},
				{"merge-base-moved-back", true},
				{"two-merge-bases", true},
			} {
				changed, err := checkIfHeadContentChanged(ctx, repo, refPrefix+"base", oldCommitID, refPrefix+tc.head)
				require.NoError(t, err)
				assert.Equal(t, tc.changed, changed, tc.head)
			}
		})
	}

	issue := &issues_model.Issue{RepoID: repo.ID, Index: 1000, PosterID: doer.ID, IsPull: true}
	require.NoError(t, db.Insert(ctx, issue))
	pr := &issues_model.PullRequest{IssueID: issue.ID, Index: issue.Index, HeadRepoID: repo.ID, BaseRepoID: repo.ID, HeadBranch: "stale-reviews-head", BaseBranch: "stale-reviews-base"}
	require.NoError(t, db.Insert(ctx, pr))
	for _, tc := range []struct {
		head  string
		stale bool
	}{{"reworded", false}, {"rebased", !git.DefaultFeatures().SupportGitMergeTree}, {"base-change-dropped", true}, {"unrelated", true}} {
		review := &issues_model.Review{IssueID: issue.ID, ReviewerID: 4, Type: issues_model.ReviewTypeApprove, CommitID: oldCommitID}
		require.NoError(t, db.Insert(ctx, review))
		newCommitID := commitID(tc.head)
		require.NoError(t, git.UpdateRef(ctx, repo, git.BranchPrefix+pr.HeadBranch, newCommitID))
		AddTestPullRequestTask(TestPullRequestOptions{
			RepoID: repo.ID, Doer: doer, Branch: pr.HeadBranch, IsSync: true, IsForcePush: true,
			OldCommitID: oldCommitID, NewCommitID: newCommitID,
		})
		assert.Equal(t, tc.stale, unittest.AssertExistsAndLoadBean(t, &issues_model.Review{ID: review.ID}).Stale, tc.head)
	}
}

func TestAddTestPullRequestTaskWithoutSync(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	var checkedPRIDs []int64
	defer test.MockVariableValue(&AddPullRequestToCheckQueue, func(prID int64) { checkedPRIDs = append(checkedPRIDs, prID) })()

	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	AddTestPullRequestTask(TestPullRequestOptions{RepoID: pr.HeadRepoID, Branch: pr.HeadBranch})
	assert.NotContains(t, checkedPRIDs, pr.ID)
}

func TestIsPatchChanged(t *testing.T) {
	ctx := t.Context()
	repo, err := git.ForceFastImportWithInit(ctx, t.TempDir(), []git.FastImportCommit{
		{Ref: "refs/heads/main", Files: []git.FastImportFile{{Path: "auth.txt", Content: "vulnerable"}, {Path: "rule.txt", Content: "none"}}},
		{Ref: "refs/heads/pr", Parent: ":1", Files: []git.FastImportFile{{Path: "rule.txt", Content: "admin"}}},
		{Ref: "refs/heads/main", Parent: ":1", Files: []git.FastImportFile{{Path: "auth.txt", Content: "fixed"}}},
		{Ref: "refs/heads/pr", Parent: ":2", Files: []git.FastImportFile{{Path: "auth.txt", Content: "fixed"}}},
		{Ref: "refs/heads/fix-rule", Parent: ":1", Files: []git.FastImportFile{{Path: "rule.txt", Content: "fixed"}}},
	})
	require.NoError(t, err)
	isChanged := func(base, head string) bool {
		changed, err := isPatchChanged(ctx, repo, "main~1", "pr~1", base, head)
		require.NoError(t, err)
		return changed
	}
	assert.False(t, isChanged("main", "pr"))
	assert.True(t, isChanged("fix-rule", "pr~1"))
}

func TestCheckIfPRContentChanged(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	require.NoError(t, pr.LoadBaseRepo(ctx))
	require.NoError(t, pr.LoadIssue(ctx))
	require.NoError(t, pr.Issue.LoadRepo(ctx))
	commitID := func(ref string) string {
		id, err := git.GetFullCommitID(ctx, pr.BaseRepo, ref)
		require.NoError(t, err)
		return id
	}
	baseRef, headRef := git.BranchPrefix+pr.BaseBranch, pr.GetGitHeadRefName()
	oldBase, oldHead := commitID(baseRef), commitID(headRef)
	defer func() {
		assert.NoError(t, git.UpdateRef(ctx, pr.BaseRepo, baseRef, oldBase))
		assert.NoError(t, git.UpdateRef(ctx, pr.BaseRepo, headRef, oldHead))
	}()

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	approval, err := issues_model.CreateReview(ctx, issues_model.CreateReviewOptions{Issue: pr.Issue, Reviewer: user, Type: issues_model.ReviewTypeApprove})
	require.NoError(t, err)
	require.NoError(t, db.Insert(ctx, &git_model.ProtectedBranch{RepoID: pr.BaseRepoID, RuleName: pr.BaseBranch, DismissStaleApprovals: true}))
	retargetToMaster := func(oldBranch string) *issues_model.Review {
		pr.BaseBranch = oldBranch
		require.NoError(t, pr.UpdateCols(ctx, "base_branch"))
		require.NoError(t, ChangeTargetBranch(ctx, pr, user, "master"))
		return unittest.AssertExistsAndLoadBean(t, &issues_model.Review{ID: approval.ID})
	}
	assert.False(t, retargetToMaster("foo").Stale)
	assert.True(t, retargetToMaster("pr-to-update").Dismissed)

	tagRef := git.TagPrefix + pr.BaseBranch
	require.NoError(t, git.UpdateRef(ctx, pr.BaseRepo, tagRef, oldBase))
	defer func() { assert.NoError(t, git.RemoveRef(ctx, pr.BaseRepo, tagRef)) }()
	isChanged := func(commits ...git.FastImportCommit) bool {
		require.NoError(t, git.ForceFastImport(ctx, pr.BaseRepo, commits))
		changed, _, err := checkIfPRContentChanged(ctx, pr, baseRef, oldHead, commitID(headRef))
		require.NoError(t, err)
		return changed
	}

	assert.True(t, isChanged(git.FastImportCommit{Ref: headRef, Files: []git.FastImportFile{{Path: "README.md", Content: "other"}}}))
	assert.True(t, isChanged(
		git.FastImportCommit{Ref: baseRef, Parent: oldBase},
		git.FastImportCommit{Ref: baseRef, Parent: oldBase},
		git.FastImportCommit{Ref: baseRef, Parent: ":1", Merges: []string{":2"}},
		git.FastImportCommit{Ref: headRef, Parent: oldHead, Merges: []string{":1", ":2"}},
	))
	assert.True(t, isChanged(
		git.FastImportCommit{Ref: baseRef, Parent: oldBase, Files: []git.FastImportFile{{Path: "fix.txt", Content: "fix"}}},
		git.FastImportCommit{Ref: headRef, Parent: oldHead, Merges: []string{":1"}},
	))

	defer test.MockVariableValue(&AddPullRequestToCheckQueue, func(_prID int64) {})()
	pushToBase := func(oldCommitID, newCommitID string) *issues_model.Review {
		approval, err := issues_model.CreateReview(ctx, issues_model.CreateReviewOptions{Issue: pr.Issue, Reviewer: user, Type: issues_model.ReviewTypeApprove})
		require.NoError(t, err)
		require.NoError(t, git.UpdateRef(ctx, pr.BaseRepo, baseRef, newCommitID))
		AddTestPullRequestTask(TestPullRequestOptions{RepoID: pr.BaseRepoID, Doer: user, Branch: pr.BaseBranch, IsSync: true, OldCommitID: oldCommitID, NewCommitID: newCommitID})
		return unittest.AssertExistsAndLoadBean(t, &issues_model.Review{ID: approval.ID})
	}
	fixCommitID, headCommitID := commitID(baseRef), commitID(headRef)
	assert.True(t, pushToBase(oldBase, fixCommitID).Dismissed)
	assert.False(t, pushToBase(fixCommitID, headCommitID).Stale)
}
