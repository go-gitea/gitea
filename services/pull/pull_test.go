// Copyright 2019 The Gitea Authors.
// All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/globallock"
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
	gitmodules := "[submodule \"sub\"]\n\tpath = sub\n\turl = ../sub\n\tignore = all\n"
	fmt.Fprintf(&stdin, "M 100644 inline .gitmodules\ndata %d\n%s\n", len(gitmodules), gitmodules)
	commit("reworded", "from "+refPrefix+"fork\n", "1\n2\n3\n4\n5 head\n")
	commit("rebased", "from "+refPrefix+"base\n", "1 base\n2\n3\n4\n5 head\n")
	commit("base-change-dropped", "from "+refPrefix+"base\n", "1\n2\n3\n4\n5 head\n")
	commit("merge-base-moved-back", "from refs/heads/master\n", "1\n2\n3\n4\n5 head\n")
	commit("two-merge-bases", twoParents, "1 base\n2\n3\n4\n5 head\n")
	commit("unrelated", "", "unrelated\n")
	commit("submodule", "from "+refPrefix+"fork\n", "1\n2\n3\n4\n5 head\n")
	fmt.Fprintf(&stdin, "M 160000 %s sub\n", strings.Repeat("1", 40))
	require.NoError(t, gitcmd.NewCommand("fast-import").WithRepo(repo).WithStdinBytes(stdin.String()).RunWithStderr(ctx))
	commitID := func(branch string) string {
		id, err := git.GetFullCommitID(ctx, repo, refPrefix+branch)
		require.NoError(t, err)
		return id
	}
	oldCommitID := commitID("old")

	for _, tc := range []struct {
		head    string
		changed bool
	}{
		{"reworded", false},
		{"rebased", false},
		{"base-change-dropped", true},
		{"merge-base-moved-back", true},
		{"two-merge-bases", true},
	} {
		changed, err := checkIfHeadContentChanged(ctx, repo, refPrefix+"base", oldCommitID, refPrefix+tc.head)
		require.NoError(t, err)
		assert.Equal(t, tc.changed, changed, tc.head)
	}

	issue := &issues_model.Issue{RepoID: repo.ID, Index: 1000, PosterID: doer.ID, IsPull: true}
	require.NoError(t, db.Insert(ctx, issue))
	pr := &issues_model.PullRequest{IssueID: issue.ID, Index: issue.Index, HeadRepoID: repo.ID, BaseRepoID: repo.ID, HeadBranch: "stale-reviews-head", BaseBranch: "stale-reviews-base"}
	require.NoError(t, db.Insert(ctx, pr))
	require.NoError(t, git.UpdateRef(ctx, repo, pr.GetGitHeadRefName(), oldCommitID))
	for _, tc := range []struct {
		head  string
		stale bool
	}{{"reworded", false}, {"base-change-dropped", true}, {"unrelated", true}, {"submodule", true}} {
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

	setHead := func(head string) {
		require.NoError(t, git.UpdateRef(ctx, repo, git.BranchPrefix+pr.HeadBranch, commitID(head)))
	}
	push := func(head string) { // what the push hook does before the queued task runs
		setHead(head)
		UpdatePullsRefs(ctx, doer, repo, pr.HeadBranch, 0)
	}
	runTask := func(oldHead, newHead string) {
		AddTestPullRequestTask(TestPullRequestOptions{
			RepoID: repo.ID, Doer: doer, Branch: pr.HeadBranch, IsSync: true, OldCommitID: commitID(oldHead), NewCommitID: commitID(newHead),
		})
	}
	addReview := func(t *testing.T, reviewType issues_model.ReviewType, commitID string) *issues_model.Review {
		review := &issues_model.Review{IssueID: issue.ID, ReviewerID: 4, Type: reviewType, CommitID: commitID}
		require.NoError(t, db.Insert(ctx, review))
		return review
	}
	assertReview := func(t *testing.T, review *issues_model.Review, stale, dismissed bool) {
		t.Helper()
		review = unittest.AssertExistsAndLoadBean(t, &issues_model.Review{ID: review.ID})
		assert.Equal(t, stale, review.Stale, "stale")
		assert.Equal(t, dismissed, review.Dismissed, "dismissed")
	}

	t.Run("LateTask", func(t *testing.T) {
		push("submodule")
		outdated := addReview(t, issues_model.ReviewTypeApprove, commitID("submodule"))
		push("base-change-dropped")
		current := addReview(t, issues_model.ReviewTypeApprove, commitID("base-change-dropped"))
		runTask("submodule", "base-change-dropped")
		runTask("old", "submodule")
		assertReview(t, outdated, true, false)
		assertReview(t, current, false, false)
	})

	t.Run("PushBack", func(t *testing.T) {
		push("old")
		review := addReview(t, issues_model.ReviewTypeApprove, oldCommitID)
		push("submodule")
		assertReview(t, review, true, false)
		push("old")
		assertReview(t, review, true, false)
	})

	t.Run("ReviewedCommitPruned", func(t *testing.T) {
		push("old")
		review := addReview(t, issues_model.ReviewTypeApprove, strings.Repeat("ab", 20))
		push("reworded")
		assertReview(t, review, false, false)
	})

	t.Run("ReviewWithoutCommit", func(t *testing.T) {
		push("old")
		review := addReview(t, issues_model.ReviewTypeApprove, "")
		push("reworded")
		assertReview(t, review, false, false)
		push("submodule")
		assertReview(t, review, true, false)
		push("submodule")
		assertReview(t, review, true, false)
	})

	t.Run("ConcurrentReview", func(t *testing.T) {
		push("old")
		require.NoError(t, issue.LoadRepo(ctx))
		require.NoError(t, issue.Repo.LoadOwner(ctx))
		gitRepo, err := git.OpenRepository(ctx, repo)
		require.NoError(t, err)
		defer gitRepo.Close()

		release, err := globallock.Lock(ctx, getPullReviewLockKey(pr.ID))
		require.NoError(t, err)
		defer release()
		var review *issues_model.Review
		var reviewErr error
		done := make(chan struct{})
		go func() {
			defer close(done)
			review, _, reviewErr = SubmitReview(ctx, doer, gitRepo, issue, issues_model.ReviewTypeApprove, "", oldCommitID, nil)
		}()
		select {
		case <-done:
			assert.Fail(t, "review stored while the head is being synchronized")
		case <-time.After(100 * time.Millisecond):
		}
		require.NoError(t, git.UpdateRef(ctx, repo, pr.GetGitHeadRefName(), commitID("submodule")))
		release()
		<-done
		require.NoError(t, reviewErr)
		assertReview(t, review, true, false)

		release, err = globallock.Lock(ctx, getPullReviewLockKey(pr.ID))
		require.NoError(t, err)
		defer release()
		pushed := make(chan struct{})
		go func() {
			defer close(pushed)
			push("old")
		}()
		select {
		case <-pushed:
			assert.Fail(t, "head synchronized without the lock")
		case <-time.After(500 * time.Millisecond):
		}
		release()
		<-pushed
		assertReview(t, review, true, false)
	})

	t.Run("DismissOnlyOutdated", func(t *testing.T) {
		require.NoError(t, db.Insert(ctx, &git_model.ProtectedBranch{RepoID: repo.ID, RuleName: pr.BaseBranch, DismissStaleApprovals: true}))
		push("submodule")
		comment := addReview(t, issues_model.ReviewTypeComment, commitID("submodule"))
		dismissed := addReview(t, issues_model.ReviewTypeApprove, commitID("submodule"))
		require.NoError(t, issues_model.DismissReview(ctx, dismissed, true))
		push("old")
		runTask("submodule", "old")
		assertReview(t, comment, true, false)
		assertReview(t, dismissed, true, true)

		approval := addReview(t, issues_model.ReviewTypeApprove, oldCommitID)
		push("reworded")
		runTask("old", "reworded")
		assertReview(t, approval, false, false)
		push("submodule")
		assertReview(t, approval, true, true)
	})

	t.Run("FailedCommit", func(t *testing.T) {
		push("old")
		approval := addReview(t, issues_model.ReviewTypeApprove, oldCommitID)
		exec := func(sqls ...string) {
			for _, sql := range sqls {
				_, err := db.GetEngine(ctx).Exec(sql)
				require.NoError(t, err)
			}
		}
		exec("PRAGMA foreign_keys=ON", "CREATE TABLE test_parent (id INTEGER PRIMARY KEY)",
			"CREATE TABLE test_child (id INTEGER REFERENCES test_parent(id) DEFERRABLE INITIALLY DEFERRED)",
			"CREATE TRIGGER test_fail_commit AFTER UPDATE OF dismissed ON review BEGIN INSERT INTO test_child VALUES (1); END")
		comments, err := movePullHead(ctx, doer, pr, oldCommitID, commitID("submodule"))
		exec("DROP TRIGGER test_fail_commit", "DROP TABLE test_child", "DROP TABLE test_parent", "PRAGMA foreign_keys=OFF")
		require.Error(t, err)
		assert.Empty(t, comments, "nothing was dismissed, so nobody may be notified")
		assertReview(t, approval, false, false)
	})

	t.Run("BaseBranchMissing", func(t *testing.T) {
		push("old")
		approval := addReview(t, issues_model.ReviewTypeApprove, oldCommitID)
		require.NoError(t, git.RemoveRef(ctx, repo, git.BranchPrefix+pr.BaseBranch))
		setHead("submodule")
		require.NoError(t, syncReopenedPullHead(ctx, pr, doer))
		assertReview(t, approval, true, true)
	})
}

func TestChangeTargetBranchReviews(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&AddPullRequestToCheckQueue, func(int64) {})()

	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	var stdin strings.Builder
	for _, branch := range [][2]string{{"protected", "master"}, {"unprotected", "master"}, {"old", "retarget-protected"}, {"head", "retarget-old"}, {"away", "retarget-head"}} {
		fmt.Fprintf(&stdin, "commit refs/heads/retarget-%s\ncommitter Test <test@example.com> 0 +0000\ndata 0\nfrom refs/heads/%s\n", branch[0], branch[1])
		if branch[1] != "master" {
			fmt.Fprintf(&stdin, "M 100644 inline %s.txt\ndata 0\n", branch[0])
		}
	}
	stdin.WriteString("reset refs/heads/retarget-old-copy\nfrom refs/heads/retarget-old\n\n")
	require.NoError(t, gitcmd.NewCommand("fast-import").WithRepo(repo).WithStdinBytes(stdin.String()).RunWithStderr(ctx))
	commitID := func(name string) string {
		id, err := git.GetFullCommitID(ctx, repo, "refs/heads/retarget-"+name)
		require.NoError(t, err)
		return id
	}
	for _, name := range []string{"protected", "unprotected", "old", "old-copy", "head"} {
		require.NoError(t, db.Insert(ctx, &git_model.Branch{RepoID: repo.ID, Name: "retarget-" + name, CommitID: commitID(name), PusherID: doer.ID}))
	}
	headCommitID, awayCommitID := commitID("head"), commitID("away")
	rule := &git_model.ProtectedBranch{RepoID: repo.ID, RuleName: "retarget-protected", RequiredApprovals: 1}
	require.NoError(t, db.Insert(ctx, rule))

	for i, tc := range []struct {
		name      string
		dismiss   bool
		targets   []string
		pushAway  bool
		dismissed bool
	}{
		{name: "SameCommits", targets: []string{"old-copy"}},
		{name: "OtherCommits", targets: []string{"protected"}},
		{name: "OtherCommitsDismissed", dismiss: true, targets: []string{"protected"}, dismissed: true},
		{name: "PushAwayAndBack", targets: []string{"protected"}, pushAway: true},
		{name: "ThroughUnprotected", dismiss: true, targets: []string{"unprotected", "protected"}, dismissed: true},
		{name: "AwayAndBack", targets: []string{"protected", "old"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule.DismissStaleApprovals, rule.IgnoreStaleApprovals = tc.dismiss, !tc.dismiss
			_, err := db.GetEngine(ctx).ID(rule.ID).AllCols().Update(rule)
			require.NoError(t, err)
			issue := &issues_model.Issue{RepoID: repo.ID, Index: int64(1000 + i), PosterID: 4, IsPull: true}
			require.NoError(t, db.Insert(ctx, issue))
			pr := &issues_model.PullRequest{IssueID: issue.ID, Index: issue.Index, HeadRepoID: repo.ID, BaseRepoID: repo.ID, HeadBranch: "retarget-head", BaseBranch: "retarget-old", MergeBase: commitID("old")}
			require.NoError(t, db.Insert(ctx, pr))
			defer func() { require.NoError(t, db.DeleteByIDs[issues_model.PullRequest](ctx, pr.ID)) }()
			require.NoError(t, git.UpdateRef(ctx, repo, pr.GetGitHeadRefName(), headCommitID))
			review := &issues_model.Review{IssueID: issue.ID, ReviewerID: doer.ID, Type: issues_model.ReviewTypeApprove, Official: true, CommitID: headCommitID}
			require.NoError(t, db.Insert(ctx, review))

			require.NoError(t, pr.LoadIssue(ctx))
			require.NoError(t, pr.Issue.LoadRepo(ctx))
			for _, target := range tc.targets {
				require.NoError(t, ChangeTargetBranch(ctx, pr, doer, "retarget-"+target))
			}
			if tc.pushAway {
				for _, head := range []string{awayCommitID, headCommitID} {
					require.NoError(t, git.UpdateRef(ctx, repo, "refs/heads/retarget-head", head))
					UpdatePullsRefs(ctx, doer, repo, pr.HeadBranch, 0)
				}
			}
			review = unittest.AssertExistsAndLoadBean(t, &issues_model.Review{ID: review.ID})
			assert.True(t, review.Stale)
			assert.Equal(t, tc.dismissed, review.Dismissed, "dismissed")
			assert.Zero(t, issues_model.GetGrantedApprovalsCount(ctx, rule, pr))
		})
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
