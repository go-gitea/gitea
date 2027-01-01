// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package wiki

import (
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/reqctx"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWikiTitleToGitPath(t *testing.T) {
	for _, test := range []struct {
		name   string
		format string
		title  string
		path   string
	}{
		{"Legacy spaces", repo_model.WikiFileTitleFormatV1, "Home Page", "Home-Page.md"},
		{"Legacy dash marker", repo_model.WikiFileTitleFormatV1, "2026-01 meeting", "2026-01 meeting.-.md"},
		{"Standard Unicode", repo_model.WikiFileTitleFormatV2, "项目 概览", "项目 概览.md"},
		{"Standard reserved characters", repo_model.WikiFileTitleFormatV2, "100% N/A", "100%25 N%2FA.md"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := &WikiContext{config: &repo_model.WikiConfig{FileTitleFormat: test.format}}
			gitPath, err := ctx.titleToGitPath("docs", test.title, ".md")
			require.NoError(t, err)
			assert.Equal(t, "docs/"+test.path, gitPath)
		})
	}
}

func TestValidateWikiGitPath(t *testing.T) {
	for _, test := range []struct {
		name         string
		gitPath      string
		title        string
		reservedName string
	}{
		{"Root page", "Home.md", "Home", ""},
		{"Raw root page", "raw.md", "raw", "raw"},
		{"Dash root page", "-.md", "-", "-"},
		{"Git directory", ".GiT", ".GiT", ".GiT"},
		{"Page under raw directory", "raw/Home.md", "Home", "raw/Home.md"},
		{"Page under dash directory", "-/Home.md", "Home", "-/Home.md"},
		{"Page under Git directory", ".GiT/Home.md", "Home", ".GiT/Home.md"},
		{"Nested page with reserved title", "docs/raw.md", "raw", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validateWikiGitPath(test.gitPath, test.title)
			if test.reservedName == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, repo_model.ErrWikiReservedName{Title: test.reservedName})
			}
		})
	}
}

func TestWikiDirectoryPaths(t *testing.T) {
	const branch = "wiki"
	fixture, err := git.ForceFastImportWithInit(t.Context(), t.TempDir(), []git.FastImportCommand{{
		Ref: git.BranchPrefix + branch,
		Files: []git.FastImportFile{
			{Path: "how-to.-/do.md", Content: "how-to-do"},
			{Path: "N%2FA.md", Content: "N/A"},
			{Path: "User Guide/Setup Notes.md", Content: "# Setup Notes"},
			{Path: "User Guide/Setup-Notes.md", Content: "# Setup-Notes"},
			{Path: "User Guide/API/N%2FA.md", Content: "# N/A"},
			{Path: "User Guide/diagram.svg", Content: "<svg/>"},
			{Path: "User-Guide/Setup-Notes.md", Content: "# Setup-Notes"},
			{Path: "openapi.yaml", Content: "# openapi"},
		},
	}})
	require.NoError(t, err)
	gitRepo, err := git.OpenRepository(t.Context(), fixture)
	require.NoError(t, err)
	defer gitRepo.Close()

	ctx := &WikiContext{
		RequestContext: reqctx.NewRequestContextForTest(t),
		Repo:           &repo_model.Repository{DefaultWikiBranch: branch},
		config:         &repo_model.WikiConfig{FileTitleFormat: repo_model.WikiFileTitleFormatV2},
		gitRepo:        gitRepo,
	}

	t.Run("Ambiguous title link", func(t *testing.T) {
		entries, parents, err := MatchGitPaths(ctx, "User Guide", "Setup-Notes")
		require.NoError(t, err)
		require.Len(t, entries, 2)
		assert.ElementsMatch(t, []string{"User Guide/Setup Notes.md", "User Guide/Setup-Notes.md"}, []string{entries[0].GitPath, entries[1].GitPath})
		assert.Empty(t, parents)
	})

	t.Run("Exact file link ranks first", func(t *testing.T) {
		entries, _, err := MatchGitPaths(ctx, "", "User-Guide/Setup-Notes.md")
		require.NoError(t, err)
		require.Len(t, entries, 2)
		assert.Equal(t, "User-Guide/Setup-Notes.md", entries[0].GitPath)
		assert.Equal(t, "User Guide/Setup-Notes.md", entries[1].GitPath)
	})

	t.Run("Encoded slash in nested page title", func(t *testing.T) {
		entries, _, err := MatchGitPaths(ctx, "User Guide", "/API/N%2FA/")
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, "User Guide/API/N%2FA.md", entries[0].GitPath)
		assert.Equal(t, "N/A", entries[0].WebTitle)
	})

	t.Run("Missing page returns matched parents", func(t *testing.T) {
		entries, parents, err := MatchGitPaths(ctx, "", "User-Guide/API/Missing")
		require.NoError(t, err)
		assert.Empty(t, entries)
		assert.ElementsMatch(t, []*MatchedGitParentDir{{GitPath: "User Guide/API"}, {GitPath: "User-Guide"}}, parents)
	})

	t.Run("Empty link returns starting directory", func(t *testing.T) {
		entries, parents, err := MatchGitPaths(ctx, "User Guide", "")
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.True(t, entries[0].IsDir)
		assert.Equal(t, "User Guide", entries[0].GitPath)
		assert.Empty(t, parents)
	})

	t.Run("List pages", func(t *testing.T) {
		entries, err := ListDirectory(ctx, "User Guide", ListDirectoryOptions{IncludePage: true})
		require.NoError(t, err)
		require.Len(t, entries, 2)
		assert.ElementsMatch(t, []string{"Setup Notes", "Setup-Notes"}, []string{entries[0].WebTitle, entries[1].WebTitle})
	})

	t.Run("V1 dash marker in dir name", func(t *testing.T) {
		entries, _, err := MatchGitPaths(ctx, "", "how-to/do")
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, "how-to.-/do.md", entries[0].GitPath)
	})

	t.Run("V1 web link with slash for full filename", func(t *testing.T) {
		entries, _, err := MatchGitPaths(ctx, "", "N/A")
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, "N%2FA.md", entries[0].GitPath)
	})
}

func TestDetectRenderablePageExt(t *testing.T) {
	assert.Equal(t, "", detectRenderablePageExt("foo"))
	assert.Equal(t, ".md", detectRenderablePageExt("foo.md"))
	_, ext := markup.DetectRendererTypeByFileExt("openapi.yaml")
	assert.Equal(t, ".yaml", ext)
	assert.Equal(t, "", detectRenderablePageExt("openapi.yaml"))
}

func TestGitPathToTitle(t *testing.T) {
	v1 := &WikiContext{config: &repo_model.WikiConfig{FileTitleFormat: repo_model.WikiFileTitleFormatV1}}
	v2 := &WikiContext{config: &repo_model.WikiConfig{FileTitleFormat: repo_model.WikiFileTitleFormatV2}}
	assert.Equal(t, "hello world", v1.GitPathToTitle("hello-world.md"))
	assert.Equal(t, "项目 概览", v2.GitPathToTitle("项目 概览.md"))
	assert.Equal(t, "parent dir / 100% N/A", v2.GitPathToTitle("parent dir/100%25 N%2FA.md"))
	assert.False(t, v2.IsContentPage("_Sidebar.md"))
	assert.False(t, v2.IsContentPage("dir/_Footer.md"))
	assert.False(t, v2.IsContentPage("image.png"))
	assert.True(t, v2.IsContentPage("dir/Home.md"))
}
