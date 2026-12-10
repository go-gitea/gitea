// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSubTree_Issue29101(t *testing.T) {
	repo, err := OpenRepositoryLocal(t.Context(), filepath.Join(testReposDir, "repo1_bare"))
	assert.NoError(t, err)
	defer repo.Close()

	commit, err := repo.GetCommit(t.Context(), "ce064814f4a0d337b333e646ece456cd39fab612")
	assert.NoError(t, err)

	// old code could produce a different error if called multiple times
	for range 10 {
		_, err = commit.SubTree(t.Context(), repo, "file1.txt")
		assert.Error(t, err)
		assert.True(t, IsErrNotExist(err))
	}
}

func TestTreeListEntriesResolvesTagAndRejectsBlob(t *testing.T) {
	repo, err := OpenRepositoryLocal(t.Context(), filepath.Join(testReposDir, "repo1_bare"))
	require.NoError(t, err)
	defer repo.Close()

	entries, err := newTree(MustIDFromString("3ad28a9149a2864384548f3d17ed7f38014c9e8a")).ListEntries(t.Context(), repo)
	require.NoError(t, err)
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	assert.Equal(t, []string{"file1.txt", "file2.txt", "foo"}, names)
	assert.True(t, entries[2].IsDir())

	_, err = newTree(MustIDFromString("e2129701f1a4d54dc44f03c93bca0a2aec7c5449")).ListEntries(t.Context(), repo)
	assert.True(t, IsErrNotExist(err))
}

func TestRepositoryGetTreeLargeCommit(t *testing.T) {
	const messageSize = 1024 * 1024
	repoFacade, err := ForceFastImportWithInit(t.Context(), t.TempDir(), []FastImportCommit{{Ref: "refs/heads/main", Message: strings.Repeat("x", messageSize)}})
	require.NoError(t, err)
	repo, err := OpenRepository(t.Context(), repoFacade)
	require.NoError(t, err)
	defer repo.Close()

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err = repo.GetTree(t.Context(), "main")
	runtime.ReadMemStats(&after)
	require.NoError(t, err)
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(messageSize))
}

func Test_GetTreePathLatestCommit(t *testing.T) {
	repo, err := OpenRepositoryLocal(t.Context(), filepath.Join(testReposDir, "repo6_blame"))
	assert.NoError(t, err)
	defer repo.Close()

	head, err := repo.GetBranchCommit(t.Context(), "master")
	require.NoError(t, err)
	assert.Equal(t, "544d8f7a3b15927cddf2299b4b562d6ebd71b6a7", head.ID.String())

	commit, err := repo.GetTreePathLatestCommit(t.Context(), "master", "blame.txt")
	assert.NoError(t, err)
	assert.NotNil(t, commit)
	assert.Equal(t, "45fb6cbc12f970b04eacd5cd4165edd11c8d7376", commit.ID.String())

	_, err = repo.GetTreePathLatestCommit(t.Context(), "master", "*.txt")
	assert.True(t, IsErrNotExist(err))

	repo.LastCommitCache.ttlFn = func() int64 { return -1 }
	_, err = head.GetCommitByPath(t.Context(), repo, "*.txt")
	assert.True(t, IsErrNotExist(err))
}

func TestTreeListEntriesRecursiveLimit(t *testing.T) {
	repo, err := OpenRepository(t.Context(), mockRepository("repo1_bare"))
	require.NoError(t, err)
	defer repo.Close()
	tree, err := repo.GetTree(t.Context(), "master")
	require.NoError(t, err)

	entries, truncated, err := tree.ListEntriesRecursiveWithSizeLimit(t.Context(), repo, 1, 4096)
	require.NoError(t, err)
	assert.True(t, truncated)
	assert.Len(t, entries, 1)

	entries, truncated, err = tree.ListEntriesRecursiveWithSizeLimit(t.Context(), repo, 100, 100)
	require.NoError(t, err)
	assert.True(t, truncated)
	assert.Len(t, entries, 1)

	entries, truncated, err = tree.ListEntriesRecursiveWithSizeLimit(t.Context(), repo, 100, 1)
	require.NoError(t, err)
	assert.True(t, truncated)
	assert.Empty(t, entries)

	entries, truncated, err = tree.ListEntriesRecursiveFast(t.Context(), repo)
	require.NoError(t, err)
	assert.False(t, truncated)
	assert.True(t, slices.ContainsFunc(entries, func(entry *TreeEntry) bool {
		return entry.IsDir() && entry.Name() == "foo"
	}))
}
