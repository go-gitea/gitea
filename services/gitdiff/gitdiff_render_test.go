// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package gitdiff

import (
	"path/filepath"
	"strings"
	"testing"

	"gitea.dev/modules/git"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/setting"

	_ "gitea.dev/modules/markup/markdown"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetDiffForRender(t *testing.T) {
	repoDir := filepath.Join(t.TempDir(), "temp-repo")
	require.NoError(t, git.InitRepositoryLocal(t.Context(), repoDir, false, git.Sha1ObjectFormat.Name(), ""))

	contentLeft := strings.Repeat("a\n", 20) +
		"mark1\n" +
		strings.Repeat("b\n", 10) +
		"mark2\n" +
		strings.Repeat("c\n", 40) +
		"mark3\n" +
		strings.Repeat("a\n", 30)
	contentRight := strings.Repeat("a\n", 20-1) +
		"mark1-x\n" +
		strings.Repeat("b\n", 10+3) +
		"mark2-x\n" +
		strings.Repeat("c\n", 40-5) +
		"mark3-x\n" +
		strings.Repeat("a\n", 30)

	gitRepo, err := git.OpenRepositoryLocal(t.Context(), filepath.Join(repoDir, ".git"))
	require.NoError(t, err)
	defer gitRepo.Close()

	require.NoError(t, git.ForceFastImport(t.Context(), gitRepo, []git.FastImportCommand{
		{Ref: "refs/heads/b1", Files: []git.FastImportFile{{Path: "foo.txt", Content: contentLeft}}},
		{Ref: "refs/heads/b2", Files: []git.FastImportFile{{Path: "foo.txt", Content: contentRight}}},
	}))

	beforeCommit, err := gitRepo.GetBranchCommit(t.Context(), "b1")
	require.NoError(t, err)
	afterCommit, err := gitRepo.GetBranchCommit(t.Context(), "b2")
	require.NoError(t, err)

	diff, err := GetDiffForRender(t.Context(), "/any/repo-link", gitRepo, &DiffOptions{
		BeforeCommitID:    beforeCommit.ID.String(),
		AfterCommitID:     afterCommit.ID.String(),
		MaxLines:          setting.Git.MaxGitDiffLines,
		MaxLineCharacters: setting.Git.MaxGitDiffLineCharacters,
		MaxFiles:          setting.Git.MaxGitDiffFiles,
	})
	require.NoError(t, err)
	require.Len(t, diff.Files, 1)

	type section struct {
		ExpandDirection string

		LastLeftIdx   int
		LastRightIdx  int
		LeftIdx       int
		RightIdx      int
		LeftHunkSize  int
		RightHunkSize int
	}
	expectedSections := []section{
		{
			ExpandDirection: "up",
			LeftIdx:         17,
			RightIdx:        17,
			LeftHunkSize:    8,
			RightHunkSize:   7,
		},
		{
			ExpandDirection: "single",
			LastLeftIdx:     24,
			LastRightIdx:    23,
			LeftIdx:         29,
			RightIdx:        28,
			LeftHunkSize:    7,
			RightHunkSize:   10,
		},
		{
			ExpandDirection: "updown",
			LastLeftIdx:     35,
			LastRightIdx:    37,
			LeftIdx:         65,
			RightIdx:        67,
			LeftHunkSize:    12,
			RightHunkSize:   7,
		},
		{
			ExpandDirection: "down",
			LastLeftIdx:     76,
			LastRightIdx:    73,
			LeftIdx:         103, // left has 103 lines
			RightIdx:        100, // right has 100 lines
		},
	}
	for idx, exp := range expectedSections {
		secLine := diff.Files[0].Sections[idx].Lines[0] // line 0 should be the "section info"
		actual := section{
			ExpandDirection: secLine.GetExpandDirection(),
			LastLeftIdx:     secLine.SectionInfo.LastLeftIdx,
			LastRightIdx:    secLine.SectionInfo.LastRightIdx,
			LeftIdx:         secLine.SectionInfo.LeftIdx,
			RightIdx:        secLine.SectionInfo.RightIdx,
			LeftHunkSize:    secLine.SectionInfo.LeftHunkSize,
			RightHunkSize:   secLine.SectionInfo.RightHunkSize,
		}
		assert.Equal(t, exp, actual, "idx=%d", idx)
	}
}

func TestGetDiffForRenderRenamedFile(t *testing.T) {
	markup.RefreshFileNamePatterns()
	repoDir := filepath.Join(t.TempDir(), "temp-repo")
	require.NoError(t, git.InitRepositoryLocal(t.Context(), repoDir, false, git.Sha1ObjectFormat.Name(), ""))

	gitRepo, err := git.OpenRepositoryLocal(t.Context(), filepath.Join(repoDir, ".git"))
	require.NoError(t, err)
	defer gitRepo.Close()

	content := "id,name\n1,Alice\n2,Bob\n"
	require.NoError(t, git.ForceFastImport(t.Context(), gitRepo, []git.FastImportCommand{
		{Ref: "refs/heads/b1", Files: []git.FastImportFile{{Path: "original/sample.csv", Content: content}, {Path: "guide.md", Content: "# Guide\n"}, {Path: "notes.md", Content: "# Notes\n"}}},
		{Ref: "refs/heads/b2", Files: []git.FastImportFile{{Path: "moved/sample.csv", Content: content}, {Path: "docs/guide.md", Content: "# Guide\n"}, {Path: "notes.txt", Content: "# Notes\n"}}},
	}))

	beforeCommit, err := gitRepo.GetBranchCommit(t.Context(), "b1")
	require.NoError(t, err)
	afterCommit, err := gitRepo.GetBranchCommit(t.Context(), "b2")
	require.NoError(t, err)

	diff, err := GetDiffForRender(t.Context(), "/any/repo-link", gitRepo, &DiffOptions{
		BeforeCommitID:    beforeCommit.ID.String(),
		AfterCommitID:     afterCommit.ID.String(),
		MaxLines:          setting.Git.MaxGitDiffLines,
		MaxLineCharacters: setting.Git.MaxGitDiffLineCharacters,
		MaxFiles:          setting.Git.MaxGitDiffFiles,
		EnableRichDiff:    true,
	})
	require.NoError(t, err)
	require.Len(t, diff.Files, 3)
	assert.Equal(t, "/any/repo-link/rich_diff?after="+afterCommit.ID.String()+"&before="+beforeCommit.ID.String()+"&old_path=guide.md&path=docs%2Fguide.md", diff.Files[0].RichDiffLink)
	assert.Empty(t, diff.Files[2].RichDiffLink)

	// the CSV diff of a renamed file needs both blobs, otherwise it panics
	diffFile := diff.Files[1]
	assert.Equal(t, DiffFileRename, diffFile.Type)
	assert.True(t, diffFile.IsBlobTypeCsv)
	assert.NotNil(t, diffFile.LeftBlob)
	assert.NotNil(t, diffFile.RightBlob)
}
