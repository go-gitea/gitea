// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package wiki

import (
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckEditPaths(t *testing.T) {
	wiki := &WikiContext{config: &repo_model.WikiConfig{FileTitleFormat: repo_model.WikiFileTitleFormatV2}}

	t.Run("Empty wiki", func(t *testing.T) {
		assert.NoError(t, wiki.checkEditPaths(t.Context(), nil, nil, EditWikiPageOptions{WikiTitle: "Home"}, "Home.md"))
		opts := EditWikiPageOptions{OldGitPath: "Home.md", WikiTitle: "Home"}
		assert.ErrorIs(t, wiki.checkEditPaths(t.Context(), nil, nil, opts, "Home.md"), util.ErrNotExist)
	})

	const branch = "wiki"
	fixture, err := git.ForceFastImportWithInit(t.Context(), t.TempDir(), []git.FastImportCommand{{
		Ref: git.BranchPrefix + branch,
		Files: []git.FastImportFile{
			{Path: "docs/Guide.md", Content: "# Guide"},
			{Path: "docs/%47uide.md", Content: "# Guide"},
			{Path: "docs/Notes.md", Content: "# Notes"},
			{Path: "archive/Guide.md", Content: "# Archived guide"},
		},
	}})
	require.NoError(t, err)
	gitRepo, err := git.OpenRepository(t.Context(), fixture)
	require.NoError(t, err)
	defer gitRepo.Close()
	commit, err := gitRepo.GetBranchCommit(t.Context(), branch)
	require.NoError(t, err)

	for _, test := range []struct {
		name       string
		opts       EditWikiPageOptions
		newGitPath string
		wantErr    error
	}{
		{
			name:       "Edit existing page",
			opts:       EditWikiPageOptions{OldGitPath: "docs/Guide.md", WikiTitle: "Guide"},
			newGitPath: "docs/Guide.md",
		},
		{
			name:       "Edit missing page",
			opts:       EditWikiPageOptions{OldGitPath: "docs/Missing.md", WikiTitle: "Missing"},
			newGitPath: "docs/Missing.md",
			wantErr:    util.ErrNotExist,
		},
		{
			name:       "Create page with existing filename",
			opts:       EditWikiPageOptions{WikiTitle: "Guide"},
			newGitPath: "docs/Guide.md",
			wantErr:    repo_model.ErrWikiAlreadyExist{Title: "Guide"},
		},
		{
			name:       "Create directory",
			opts:       EditWikiPageOptions{WikiTitle: "Home", createDirectory: true},
			newGitPath: "docs/appendix/Home.md",
		},
		{
			name:       "Create existing directory",
			opts:       EditWikiPageOptions{WikiTitle: "Home", createDirectory: true},
			newGitPath: "docs/Home.md",
			wantErr:    repo_model.ErrWikiAlreadyExist{Title: "docs"},
		},
		{
			name:       "File blocks parent directory",
			opts:       EditWikiPageOptions{WikiTitle: "Home", createDirectory: true},
			newGitPath: "docs/Guide.md/appendix/Home.md",
			wantErr:    repo_model.ErrWikiAlreadyExist{Title: "docs/Guide.md"},
		},
		{
			name:       "Consolidate same-title pages in one directory",
			opts:       EditWikiPageOptions{OldGitPath: "docs/%47uide.md", WikiTitle: "Guide"},
			newGitPath: "docs/Guide.md",
		},
		{
			name:       "Rename onto a different page",
			opts:       EditWikiPageOptions{OldGitPath: "docs/Notes.md", WikiTitle: "Guide"},
			newGitPath: "docs/Guide.md",
			wantErr:    repo_model.ErrWikiAlreadyExist{Title: "Guide"},
		},
		{
			name:       "Move onto same-title page in another directory",
			opts:       EditWikiPageOptions{OldGitPath: "archive/Guide.md", WikiTitle: "Guide"},
			newGitPath: "docs/Guide.md",
			wantErr:    repo_model.ErrWikiAlreadyExist{Title: "Guide"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := wiki.checkEditPaths(t.Context(), gitRepo, commit, test.opts, test.newGitPath)
			if test.wantErr == nil {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, test.wantErr)
			}
		})
	}
}
