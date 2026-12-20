// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCommitsCount(t *testing.T) {
	bareRepo1 := mockRepository("repo1_bare")
	revision := []string{"8006ff9adbf0cb94da7dad9e537e53817f9fa5c0"}

	// The three commits on this revision are dated 2018-04-18, 2017-12-19 and 2017-12-19.
	for _, tc := range []struct {
		name     string
		options  CommitsCountOptions
		expected int64
	}{
		{"revision", CommitsCountOptions{Revision: revision}, 3},
		{"no filter", CommitsCountOptions{Revision: revision}, 3},
		{"since keeps newer commits", CommitsCountOptions{Revision: revision, Since: "2018-01-01"}, 1},
		{"until keeps older commits", CommitsCountOptions{Revision: revision, Until: "2018-01-01"}, 2},
		{"since and until bound the range", CommitsCountOptions{Revision: revision, Since: "2017-12-19T22:16:00-08:00", Until: "2018-01-01"}, 1},
		{"without base", CommitsCountOptions{Not: "master", Revision: []string{"branch1"}}, 2},
		{"wildcard is literal", CommitsCountOptions{Revision: []string{"master"}, RelPath: []string{"*.txt"}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commitsCount, err := CommitsCount(t.Context(), bareRepo1, tc.options)
			assert.NoError(t, err)
			assert.Equal(t, tc.expected, commitsCount)
		})
	}

	commitsCount, err := BranchAndTagCommitsCount(t.Context(), bareRepo1, "*.txt")
	assert.NoError(t, err)
	assert.Zero(t, commitsCount)
}

func TestPathsWithSpecialCharacters(t *testing.T) {
	// as patterns, most of these paths would match "a.txt"
	paths := []string{"*.txt", "?.txt", "[a].txt", ":a.txt", "-a.txt"}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.protectNTFS")
	t.Setenv("GIT_CONFIG_VALUE_0", "false")
	files := make([]FastImportFile, len(paths))
	for i, path := range paths {
		files[i] = FastImportFile{Path: path, Content: path}
	}
	repoFacade, err := ForceFastImportWithInit(t.Context(), t.TempDir(), []FastImportCommit{
		{Ref: "refs/heads/main", Files: []FastImportFile{{Path: "a.txt", Content: "1"}}},
		{Ref: "refs/heads/main", Parent: ":1", Files: files},
		{Ref: "refs/heads/main", Parent: ":2", Files: []FastImportFile{{Path: "a.txt", Content: "2"}}},
	})
	require.NoError(t, err)
	repo, err := OpenRepository(t.Context(), repoFacade)
	require.NoError(t, err)
	defer repo.Close()
	head, err := repo.GetBranchCommit(t.Context(), "main")
	require.NoError(t, err)
	expected, err := head.Parent(t.Context(), repo, 0)
	require.NoError(t, err)

	for _, path := range paths {
		commit, err := repo.GetTreePathLatestCommit(t.Context(), "main", path)
		require.NoError(t, err, path)
		assert.Equal(t, expected.ID, commit.ID, path)

		commit, err = repo.getCommitByPathWithID(t.Context(), head.ID, path)
		require.NoError(t, err, path)
		assert.Equal(t, expected.ID, commit.ID, path)

		commits, _, err := repo.CommitsByFileAndRange(t.Context(), CommitsByFileAndRangeOptions{Revision: "main", File: path, Page: 1})
		require.NoError(t, err, path)
		assert.Len(t, commits, 1, path)

		commitsCount, err := FileCommitsCount(t.Context(), repoFacade, "main", path)
		require.NoError(t, err, path)
		assert.EqualValues(t, 1, commitsCount, path)
	}
}
