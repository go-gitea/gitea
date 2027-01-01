// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"strconv"
	"testing"
	"time"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	"gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/commitstatus"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/queue"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/services/automergequeue"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPullRequest_AddToTaskQueue(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	idChan := make(chan int64, 10)
	testHandler := func(items ...string) []string {
		for _, s := range items {
			id, _ := strconv.ParseInt(s, 10, 64)
			idChan <- id
		}
		return nil
	}

	cfg, err := setting.GetQueueSettings(setting.CfgProvider, "pr_patch_checker")
	assert.NoError(t, err)
	prPatchCheckerQueue, err = queue.NewWorkerPoolQueueWithContext(t.Context(), "pr_patch_checker", cfg, testHandler, true)
	assert.NoError(t, err)

	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	StartPullRequestCheckImmediately(t.Context(), pr)

	assert.Eventually(t, func() bool {
		pr = unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
		return pr.Status == issues_model.PullRequestStatusChecking
	}, 1*time.Second, 100*time.Millisecond)

	has, err := prPatchCheckerQueue.Has(strconv.FormatInt(pr.ID, 10))
	assert.True(t, has)
	assert.NoError(t, err)

	go prPatchCheckerQueue.Run()

	select {
	case id := <-idChan:
		assert.Equal(t, pr.ID, id)
	case <-time.After(time.Second):
		assert.FailNow(t, "Timeout: nothing was added to pullRequestQueue")
	}

	has, err = prPatchCheckerQueue.Has(strconv.FormatInt(pr.ID, 10))
	assert.False(t, has)
	assert.NoError(t, err)

	pr = unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	assert.Equal(t, issues_model.PullRequestStatusChecking, pr.Status)

	prPatchCheckerQueue.ShutdownWait(time.Second)
	prPatchCheckerQueue = nil
}

func TestCheckSigningRequirementsHeadCommits(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	require.NoError(t, pr.LoadBaseRepo(ctx))
	require.NoError(t, pr.LoadHeadRepo(ctx))

	check := func() error {
		pb, err := git_model.GetFirstMatchProtectedBranchRule(ctx, pr.BaseRepoID, pr.BaseBranch)
		require.NoError(t, err)
		return checkSigningRequirements(ctx, pr, pb, nil, repo_model.MergeStyleFastForwardOnly)
	}

	// No protected branch rule on the base branch: the check must pass.
	require.NoError(t, check())

	// Protected branch without RequireSignedCommits: the check must still pass.
	require.NoError(t, git_model.UpdateProtectBranch(ctx, pr.BaseRepo, &git_model.ProtectedBranch{
		RepoID:               pr.BaseRepoID,
		RuleName:             pr.BaseBranch,
		RequireSignedCommits: false,
	}, git_model.WhitelistOptions{}))
	require.NoError(t, check())

	// With RequireSignedCommits enabled: the test fixture commits have no signatures,
	// so the check must report ErrHeadCommitsNotAllVerified.
	pb, err := git_model.GetFirstMatchProtectedBranchRule(ctx, pr.BaseRepoID, pr.BaseBranch)
	require.NoError(t, err)
	require.NotNil(t, pb)
	pb.RequireSignedCommits = true
	require.NoError(t, git_model.UpdateProtectBranch(ctx, pr.BaseRepo, pb, git_model.WhitelistOptions{}))
	require.ErrorIs(t, check(), ErrHeadCommitsNotAllVerified)
}

func TestCheckPullMergeable(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	prUnit := unittest.AssertExistsAndLoadBean(t, &repo_model.RepoUnit{RepoID: pr.BaseRepoID, Type: unit.TypePullRequests})
	prUnit.PullRequestsConfig().AllowMerge = false
	require.NoError(t, repo_model.UpdateRepoUnitConfig(ctx, prUnit))
	require.NoError(t, pr.LoadBaseRepo(ctx))
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	perm, err := access_model.GetDoerRepoPermission(ctx, pr.BaseRepo, doer)
	require.NoError(t, err)

	check := func() (string, error) {
		return CheckPullMergeable(ctx, doer, &perm, pr, MergeCheckTypeGeneral, repo_model.MergeStyleMerge, false)
	}
	_, err = check()
	require.ErrorAs(t, err, &ErrInvalidMergeStyle{})

	headRefCommitID := "985f0301dba5e7b34be866819cd15ad3d8f508ee"
	pr.HeadBranch = "master"
	require.NoError(t, db.Insert(ctx, &git_model.CommitStatus{RepoID: pr.BaseRepoID, SHA: headRefCommitID, Index: 1, Context: "ci", State: commitstatus.CommitStatusSuccess}))
	require.NoError(t, db.Insert(ctx, &git_model.ProtectedBranch{RepoID: pr.BaseRepoID, RuleName: pr.BaseBranch, EnableStatusCheck: true, StatusCheckContexts: []string{"ci"}, RequireMergeQueue: true}))
	headCommitID, err := check()
	require.NoError(t, err)
	assert.Equal(t, headRefCommitID, headCommitID)
}

func TestMarkPullRequestAsMergeable(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	prPatchCheckerQueue = queue.CreateUniqueQueue(graceful.GetManager().ShutdownContext(), "pr_patch_checker", func(items ...string) []string { return nil })
	go prPatchCheckerQueue.Run()
	defer func() {
		prPatchCheckerQueue.ShutdownWait(time.Second)
		prPatchCheckerQueue = nil
	}()

	addToQueuePullChan := make(chan automergequeue.AutoMergeItem, 1)
	defer test.MockVariableValue(&automergequeue.AddToQueue, func(item automergequeue.AutoMergeItem) { addToQueuePullChan <- item })()

	ctx := t.Context()
	_, _ = db.GetEngine(ctx).ID(2).Update(&issues_model.PullRequest{Status: issues_model.PullRequestStatusChecking})
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	require.False(t, pr.HasMerged)
	require.Equal(t, issues_model.PullRequestStatusChecking, pr.Status)

	err := pull.ScheduleAutoMerge(ctx, &user_model.User{ID: 99999}, pr.ID, repo_model.MergeStyleMerge, "test msg", true)
	require.NoError(t, err)

	exist, scheduleMerge, err := pull.GetScheduledMergeByPullID(ctx, pr.ID)
	require.NoError(t, err)
	assert.True(t, exist)
	assert.True(t, scheduleMerge.Doer.IsGhost())

	markPullRequestAsMergeable(ctx, pr)
	pr = unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	require.Equal(t, issues_model.PullRequestStatusMergeable, pr.Status)

	select {
	case item := <-addToQueuePullChan:
		assert.EqualValues(t, "pr:2:985f0301dba5e7b34be866819cd15ad3d8f508ee", item) // ref: refs/pull/3/head
	case <-time.After(1 * time.Second):
		assert.FailNow(t, "Timeout: nothing was added to automergequeue")
	}
}

func TestMergeableState(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	assert.Equal(t, "clean", MergeableState(t.Context(), pr))

	for status, expected := range map[issues_model.PullRequestStatus]string{
		issues_model.PullRequestStatusChecking:  "unknown",
		issues_model.PullRequestStatusConflict:  "dirty",
		issues_model.PullRequestStatusUnrelated: "dirty",
		issues_model.PullRequestStatusAncestor:  "blocked",
	} {
		pr.Status = status
		assert.Equal(t, expected, MergeableState(t.Context(), pr), status)
	}
	pr.Status = issues_model.PullRequestStatusMergeable

	restoreTitle := test.MockVariableValue(&pr.Issue.Title, "WIP: "+pr.Issue.Title)
	assert.Equal(t, "blocked", MergeableState(t.Context(), pr))
	restoreTitle()

	require.NoError(t, db.Insert(t.Context(), &git_model.ProtectedBranch{RepoID: pr.BaseRepoID, RuleName: pr.BaseBranch, RequiredApprovals: 1}))
	assert.Equal(t, "blocked", MergeableState(t.Context(), pr))
}
