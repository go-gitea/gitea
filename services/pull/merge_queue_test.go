// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"testing"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMergeQueueRequiredContexts(t *testing.T) {
	assert.Equal(t,
		[]string{"CI / test (merge_group)", "CI / lint (merge_group)", "CI / build (merge_group)", "CI (pull_request) / *"},
		MergeQueueRequiredContexts([]string{"CI / test (pull_request)", "CI / lint (pull_request_target)", "CI / build (push)", "CI (pull_request) / *"}),
	)
}

func TestIsBackMerge(t *testing.T) {
	pb := &git_model.ProtectedBranch{RepoID: 1, RuleName: "develop", ProtectedBranchConfig: git_model.ProtectedBranchConfig{
		RequireMergeQueue: true, MergeQueue: git_model.MergeQueueConfig{MergeMethod: repo_model.MergeStyleSquash, BackMergeBranchPatterns: "release/*; backmerge/**"},
	}}
	pr := issues_model.PullRequest{BaseRepoID: 1, HeadRepoID: 1, BaseBranch: "develop", HeadBranch: "backmerge/release/20261201"}
	assert.Equal(t, repo_model.MergeStyleMerge, MergeQueueMethod(pb, &pr))
	fork, other, agit, layer := pr, pr, pr, pr
	fork.HeadRepoID, other.HeadBranch, agit.Flow, layer.BaseBranch = 2, "feature/release/x", issues_model.PullRequestFlowAGit, "feature/base"
	for _, pr := range []*issues_model.PullRequest{&fork, &other, &agit, &layer} {
		assert.Equal(t, repo_model.MergeStyleSquash, MergeQueueMethod(pb, pr), pr.HeadBranch)
	}
	pb.RequireMergeQueue = false
	assert.False(t, IsBackMerge(pb, &pr))
}

func TestQueuedPullHeadAndBaseChanges(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	require.NoError(t, pr.LoadBaseRepo(ctx))
	entry := &MergeQueueEntry{MergeQueueEntry: &pull_model.MergeQueueEntry{PullID: pr.ID, HeadSHA: pr.MergeBase}, PullRequest: pr, Enqueuer: pr.BaseRepo.MustOwner(ctx)}
	entries := []*MergeQueueEntry{entry}
	require.ErrorAs(t, MergeQueuePullRequests(ctx, entries, nil), new(ErrSHADoesNotMatch))

	pr.BaseBranch = "MASTER"
	require.ErrorContains(t, MergeQueuePullRequests(ctx, entries, nil), "no longer targets MASTER")

	pr.BaseBranch, entry.GroupRef = "queue-lease", pr.GetGitHeadRefName()
	require.NoError(t, pr.UpdateCols(ctx, "base_branch"))
	head, err := git.GetFullCommitID(ctx, pr.BaseRepo, entry.GroupRef)
	require.NoError(t, err)
	parent, err := git.GetFullCommitID(ctx, pr.BaseRepo, head+"^")
	require.NoError(t, err)
	entry.HeadSHA, entry.BaseSHA, entry.GroupHeadSHA = head, parent, head
	require.NoError(t, git.CreateBranch(ctx, pr.BaseRepo, pr.BaseBranch, parent+"^"))
	rewound, err := git.GetBranchCommitID(ctx, pr.BaseRepo, pr.BaseBranch)
	require.NoError(t, err)
	require.ErrorAs(t, MergeQueuePullRequests(ctx, entries, nil), new(*git.ErrPushOutOfDate))
	current, err := git.GetBranchCommitID(ctx, pr.BaseRepo, pr.BaseBranch)
	require.NoError(t, err)
	assert.Equal(t, rewound, current)
	assert.Empty(t, unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: pr.ID}).MergedCommitID)

	require.NoError(t, git.RemoveRef(ctx, pr.BaseRepo, git.BranchPrefix+pr.BaseBranch))
	require.ErrorAs(t, MergeQueuePullRequests(ctx, entries, nil), new(*git.ErrPushOutOfDate))
	assert.False(t, git.IsBranchExist(ctx, pr.BaseRepo, pr.BaseBranch))

	require.NoError(t, db.Insert(ctx, &pull_model.MergeQueueEntry{RepoID: pr.BaseRepoID, BaseBranch: pr.BaseBranch, PullID: pr.ID}))
	defer test.MockVariableValue(&setting.Repository.PullRequest.RetargetChildrenOnMerge, true)()
	require.NoError(t, AdjustPullsCausedByBranchDeleted(ctx, entry.Enqueuer, pr.BaseRepo, pr.BaseBranch))
	unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: pr.ID, BaseBranch: pr.BaseRepo.DefaultBranch})
}
