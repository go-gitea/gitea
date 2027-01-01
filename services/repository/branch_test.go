// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"testing"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanDeleteBranchDefaultTargets(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})

	rule := &git_model.ProtectedBranch{
		RepoID: repo.ID, RuleName: "*",
		ProtectedBranchConfig: git_model.ProtectedBranchConfig{CanPush: true, CanDelete: true},
	}
	require.NoError(t, db.Insert(ctx, rule))
	assert.NoError(t, CanDeleteBranch(ctx, repo, "branch2", owner))
	assert.ErrorIs(t, CanDeleteBranch(ctx, repo, repo.DefaultBranch, owner), ErrBranchIsDefault)

	pullRequestUnit, err := repo.GetUnit(ctx, unit.TypePullRequests)
	assert.NoError(t, err)
	pullRequestConfig := pullRequestUnit.PullRequestsConfig()
	pullRequestConfig.DefaultTargetBranch = "branch2"
	pullRequestUnit.Config = pullRequestConfig
	assert.NoError(t, repo_model.UpdateRepoUnitConfig(ctx, pullRequestUnit))
	repo.Units = nil

	assert.ErrorIs(t, CanDeleteBranch(ctx, repo, "branch2", owner), ErrBranchIsDefault)
}

func TestSyncBranchesToDBUsesGitState(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	gitRepo, err := git.OpenRepository(ctx, repo)
	require.NoError(t, err)
	defer gitRepo.Close()

	_, err = db.GetEngine(ctx).Where("repo_id=? AND name=?", repo.ID, "master").Update(&git_model.Branch{CommitID: "985f0301dba5e7b34be866819cd15ad3d8f508ee"})
	require.NoError(t, err)
	_, err = db.GetEngine(ctx).Where("repo_id=? AND name=?", repo.ID, "foo").Cols("is_deleted").Update(&git_model.Branch{IsDeleted: false})
	require.NoError(t, err)
	require.NoError(t, git_model.MarkBranchAsDeleted(ctx, repo.ID, "develop", 1))

	require.NoError(t, SyncBranchesToDB(ctx, repo, 2, gitRepo, []string{"master", "foo", "develop", "pr-to-update"}))

	loadBranch := func(name string) *git_model.Branch {
		return unittest.AssertExistsAndLoadBean(t, &git_model.Branch{RepoID: repo.ID, Name: name})
	}
	assert.Equal(t, "65f1bf27bc3bf70f64657658635e66094edbcb4d", loadBranch("master").CommitID)
	assert.True(t, loadBranch("foo").IsDeleted)
	assert.False(t, loadBranch("develop").IsDeleted)
	assert.Equal(t, "62fb502a7172d4453f0322a2cc85bddffa57f07a", loadBranch("pr-to-update").CommitID)
}

func TestSyncBranchesToDBDefaultBranch(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	for _, tc := range []struct {
		name      string
		dbEmpty   bool
		dbDefault string
		branches  []string
		expected  string
	}{
		{name: "KeepDefaultBranch", dbEmpty: true, dbDefault: "main", branches: []string{"dev", "main"}, expected: "main"},
		{name: "GuessMaster", dbEmpty: true, dbDefault: "custom", branches: []string{"branch-0", "master"}, expected: "master"},
		{name: "RepairWithFirstBranchByName", dbDefault: "gone", branches: []string{"zeta", "alpha"}, expected: "alpha"},
		{name: "KeepDefaultOfConcurrentInit", dbDefault: "dev", branches: []string{"dev", "main"}, expected: "dev"},
		{name: "StayEmptyWithoutBranches", dbEmpty: true, dbDefault: "main", expected: "main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, err := CreateRepositoryDirectly(t.Context(), user2, user2, CreateRepoOptions{Name: "default-branch-test", DefaultBranch: "main"}, true)
			require.NoError(t, err)
			t.Cleanup(func() {
				assert.NoError(t, DeleteRepositoryDirectly(context.WithoutCancel(t.Context()), repo.ID))
			})
			require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(t.Context(), &repo_model.Repository{ID: repo.ID, IsEmpty: tc.dbEmpty, DefaultBranch: tc.dbDefault}, "is_empty", "default_branch"))
			require.NoError(t, git.SetDefaultBranch(t.Context(), repo, tc.dbDefault))
			commits := make([]git.FastImportCommand, len(tc.branches))
			for i, branch := range tc.branches {
				commits[i].Ref = git.BranchPrefix + branch
			}
			require.NoError(t, git.ForceFastImport(t.Context(), repo, commits))
			gitRepo, err := git.OpenRepository(t.Context(), repo)
			require.NoError(t, err)
			defer gitRepo.Close()

			require.NoError(t, SyncBranchesToDB(t.Context(), repo, user2.ID, gitRepo, append(tc.branches, "deleted")))

			dbRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: repo.ID})
			assert.Equal(t, len(tc.branches) == 0, dbRepo.IsEmpty)
			assert.Equal(t, tc.expected, dbRepo.DefaultBranch)
			assert.Equal(t, dbRepo.IsEmpty, repo.IsEmpty)
			assert.Equal(t, tc.expected, repo.DefaultBranch)
			headBranch, err := git.GetDefaultBranch(t.Context(), repo)
			require.NoError(t, err)
			assert.Equal(t, tc.expected, headBranch)
		})
	}
}

func TestIsReservedMergeQueueBranchName(t *testing.T) {
	oldPrefix := setting.Repository.PullRequest.MergeQueueBranchPrefix
	setting.Repository.PullRequest.MergeQueueBranchPrefix = "gitea-merge-queue/"
	t.Cleanup(func() { setting.Repository.PullRequest.MergeQueueBranchPrefix = oldPrefix })

	for _, name := range []string{"gitea-merge-queue", "gitea-merge-queue/main/pr-1"} {
		if !isReservedMergeQueueBranchName(name) {
			t.Fatalf("expected %q to be reserved", name)
		}
	}
	for _, name := range []string{"main", "feature/gitea-merge-queue", "gitea-merge-queue-2"} {
		if isReservedMergeQueueBranchName(name) {
			t.Fatalf("expected %q not to be reserved", name)
		}
	}
}
