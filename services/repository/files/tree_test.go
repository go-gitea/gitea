// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package files

import (
	"html/template"
	"testing"

	"gitea.dev/models/unittest"
	"gitea.dev/modules/fileicon"
	"gitea.dev/modules/git"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetTreeBySHA(t *testing.T) {
	unittest.PrepareTestEnv(t)
	ctx, _ := contexttest.MockContext(t, "user2/repo1")
	contexttest.LoadRepo(t, ctx, 1)
	contexttest.LoadRepoCommit(t, ctx)
	contexttest.LoadUser(t, ctx, 2)
	contexttest.LoadGitRepo(t, ctx)
	defer ctx.Repo.GitRepo.Close()

	page := 1
	perPage := 10
	ctx.SetPathParam("sha", ctx.Repo.Repository.DefaultBranch)

	tree, err := GetTreeBySHA(ctx, ctx.Repo.Repository, ctx.Repo.GitRepo, ctx.PathParam("sha"), page, perPage, true)
	assert.NoError(t, err)
	expectedTree := &api.GitTreeResponse{
		SHA: "2a2f1d4670728a2e10049e345bd7a276468beab6",
		URL: "https://try.gitea.io/api/v1/repos/user2/repo1/git/trees/2a2f1d4670728a2e10049e345bd7a276468beab6",
		Entries: []api.GitEntry{
			{
				Path: "README.md",
				Mode: "100644",
				Type: "blob",
				Size: 30,
				SHA:  "4b4851ad51df6a7d9f25c979345979eaeb5b349f",
				URL:  "https://try.gitea.io/api/v1/repos/user2/repo1/git/blobs/4b4851ad51df6a7d9f25c979345979eaeb5b349f",
			},
		},
		Truncated:  false,
		Page:       1,
		TotalCount: 1,
	}

	assert.Equal(t, expectedTree, tree)

	t.Run("TruncatedListing", func(t *testing.T) {
		defer test.MockVariableValue(&maxRecursiveTreeEntries, 1)()
		tree, err := GetTreeBySHA(ctx, ctx.Repo.Repository, ctx.Repo.GitRepo, "sub-home-md-img-check", 1, perPage, true)
		require.NoError(t, err)
		assert.Len(t, tree.Entries, 1)
		assert.True(t, tree.Truncated)
		// a client that pages until "truncated" is false has to get there behind the last page
		tree, err = GetTreeBySHA(ctx, ctx.Repo.Repository, ctx.Repo.GitRepo, "sub-home-md-img-check", 2, perPage, true)
		require.NoError(t, err)
		assert.Empty(t, tree.Entries)
		assert.False(t, tree.Truncated)
	})
}

func TestGetTreeViewNodes(t *testing.T) {
	unittest.PrepareTestEnv(t)

	ctx, _ := contexttest.MockContext(t, "user2/repo1")
	ctx.Repo.RefFullName = git.RefNameFromBranch("sub-home-md-img-check")
	contexttest.LoadRepo(t, ctx, 1)
	contexttest.LoadRepoCommit(t, ctx)
	contexttest.LoadUser(t, ctx, 2)
	contexttest.LoadGitRepo(t, ctx)
	defer ctx.Repo.GitRepo.Close()

	curRepoLink := "/any/repo-link"
	renderedIconPool := fileicon.NewRenderedIconPool()
	mockIconForFile := func(id string) template.HTML {
		return template.HTML(`<svg class="svg git-entry-icon octicon-file" width="16" height="16" aria-hidden="true"><use href="#` + id + `"></use></svg>`)
	}
	mockIconForFolder := func() template.HTML {
		// With basic theme (default for folders), we get octicon icons without IDs
		return template.HTML(`<span>octicon-file-directory-fill(16/)</span>`)
	}
	mockOpenIconForFolder := func() template.HTML {
		// With basic theme (default for folders), we get octicon icons without IDs
		return template.HTML(`<span>octicon-file-directory-open-fill(16/)</span>`)
	}
	treeNodes, err := GetTreeViewNodes(ctx, curRepoLink, renderedIconPool, ctx.Repo.GitRepo, ctx.Repo.Commit, "", "")
	assert.NoError(t, err)
	expectedNodes := []*TreeViewNode{
		{
			EntryName:     "docs",
			EntryMode:     "tree",
			FullPath:      "docs",
			EntryIcon:     mockIconForFolder(),
			EntryIconOpen: mockOpenIconForFolder(),
		},
	}
	assert.Equal(t, expectedNodes, treeNodes)

	treeNodes, err = GetTreeViewNodes(ctx, curRepoLink, renderedIconPool, ctx.Repo.GitRepo, ctx.Repo.Commit, "", "docs/README.md")
	assert.NoError(t, err)
	expectedNodes[0].Children = []*TreeViewNode{
		{
			EntryName: "README.md",
			EntryMode: "blob",
			FullPath:  "docs/README.md",
			EntryIcon: mockIconForFile(`svg-mfi-readme`),
		},
	}
	assert.Equal(t, expectedNodes, treeNodes)

	treeNodes, err = GetTreeViewNodes(ctx, curRepoLink, renderedIconPool, ctx.Repo.GitRepo, ctx.Repo.Commit, "docs", "README.md")
	assert.NoError(t, err)
	assert.Equal(t, expectedNodes[0].Children, treeNodes)
}
