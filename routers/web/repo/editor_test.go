// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"strings"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/services/context"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEditorUtils(t *testing.T) {
	unittest.PrepareTestEnv(t)
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	t.Run("getUniquePatchBranchName", func(t *testing.T) {
		branchName := getUniquePatchBranchName(t.Context(), "user2", repo)
		assert.Equal(t, "user2-patch-1", branchName)
	})
	t.Run("getClosestParentWithFiles", func(t *testing.T) {
		gitRepo, _ := git.OpenRepository(t.Context(), repo)
		defer gitRepo.Close()
		treePath := getClosestParentWithFiles(t.Context(), gitRepo, "sub-home-md-img-check", "docs/foo/bar")
		assert.Equal(t, "docs", treePath)
		treePath = getClosestParentWithFiles(t.Context(), gitRepo, "sub-home-md-img-check", "any/other")
		assert.Empty(t, treePath)
	})
	t.Run("getParentTreeFields", func(t *testing.T) {
		treeNames, treePaths := getParentTreeFields("a/bc/d")
		assert.Equal(t, []string{"a", "bc", "d"}, treeNames)
		assert.Equal(t, []string{"a", "a/bc", "a/bc/d"}, treePaths)

		// the paths share the memory of the tree path, so only the two slices are allocated
		longTreePath := strings.Repeat("a/", 1000)
		assert.LessOrEqual(t, testing.AllocsPerRun(1, func() { getParentTreeFields(longTreePath) }), float64(2))
	})
	t.Run("editorContentWithDominantLineEnding", func(t *testing.T) {
		assert.Equal(t, "a\nb\n", editorContentWithDominantLineEnding("a\r\nb\r\n", ""))
		assert.Equal(t, "a\nb\n", editorContentWithDominantLineEnding("a\r\nb\r\n", "x\r\ny\n"))
		assert.Equal(t, "a\r\nb\r\n", editorContentWithDominantLineEnding("a\r\nb\r\n", "x\r\ny\r\nz\n"))
	})
}

func TestPrepareCommitFormOptionsArchivedBaseRepo(t *testing.T) {
	unittest.PrepareTestEnv(t)

	ctx, _ := contexttest.MockContext(t, "/user13/repo11/_edit/master/README.md")
	contexttest.LoadUser(t, ctx, 13)
	contexttest.LoadRepo(t, ctx, 11)
	contexttest.LoadGitRepo(t, ctx)
	defer ctx.Repo.GitRepo.Close()

	require.NoError(t, ctx.Repo.Repository.GetBaseRepo(ctx))
	require.NotNil(t, ctx.Repo.Repository.BaseRepo)

	opts, err := context.PrepareCommitFormOptions(ctx, ctx.Doer, ctx.Repo.Repository, ctx.Repo.Permission, git.RefNameFromBranch("master"))
	require.NoError(t, err)
	assert.True(t, opts.CanCreateBasePullRequest)
	assert.True(t, opts.CanCreatePullRequest)

	ctx.Repo.Repository.BaseRepo.IsArchived = true
	opts, err = context.PrepareCommitFormOptions(ctx, ctx.Doer, ctx.Repo.Repository, ctx.Repo.Permission, git.RefNameFromBranch("master"))
	require.NoError(t, err)
	assert.False(t, opts.CanCreateBasePullRequest)
	assert.False(t, opts.CanCreatePullRequest)

	ctx.Repo.Repository.Units = append(ctx.Repo.Repository.Units, &repo_model.RepoUnit{Type: unit.TypePullRequests})
	opts, err = context.PrepareCommitFormOptions(ctx, ctx.Doer, ctx.Repo.Repository, ctx.Repo.Permission, git.RefNameFromBranch("master"))
	require.NoError(t, err)
	assert.False(t, opts.CanCreateBasePullRequest)
	assert.True(t, opts.CanCreatePullRequest)
}
