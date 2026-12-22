// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"path/filepath"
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

type infoOnlyBatch struct{ CatFileBatchCloser }

func (infoOnlyBatch) QueryContent(_obj string) (*CatFileObject, BufferedReader, error) {
	return nil, nil, assert.AnError
}

func TestGetTreeWithoutReadingContent(t *testing.T) {
	repo, err := OpenRepository(t.Context(), mockRepository("repo1_bare"))
	require.NoError(t, err)
	defer repo.Close()

	batch, err := NewBatch(t.Context(), repo, nil)
	require.NoError(t, err)
	repo.catFileBatchCloser = infoOnlyBatch{batch}
	for ref, want := range map[string]string{
		"branch1":        "7e3b688f3369ca28ebafbda9f8ef39713dd12fc8",
		"refs/tags/test": "f1a6cb52b2d16773290cefe49ad0684b50a4f930",
	} {
		tree, err := repo.GetTree(t.Context(), ref)
		require.NoError(t, err)
		assert.Equal(t, want, tree.ID.String(), ref)
	}
	_, err = repo.GetTree(t.Context(), "master^{tree}")
	assert.True(t, IsErrNotExist(err))
}

func TestGetTreeHashLengthBranch(t *testing.T) {
	branch := strings.Repeat("x", Sha1ObjectFormat.FullLength())
	fixture, err := ForceFastImportWithInit(t.Context(), t.TempDir(), []FastImportCommand{{Ref: BranchPrefix + branch}})
	require.NoError(t, err)
	repo, err := OpenRepository(t.Context(), fixture)
	require.NoError(t, err)
	defer repo.Close()

	tree, err := repo.GetTree(t.Context(), branch)
	require.NoError(t, err)
	assert.Equal(t, Sha1ObjectFormat.EmptyTree(), tree.ID)
}

func Test_GetTreePathLatestCommit(t *testing.T) {
	repo, err := OpenRepositoryLocal(t.Context(), filepath.Join(testReposDir, "repo6_blame"))
	assert.NoError(t, err)
	defer repo.Close()

	commitID, err := repo.GetBranchCommitID(t.Context(), "master")
	assert.NoError(t, err)
	assert.Equal(t, "544d8f7a3b15927cddf2299b4b562d6ebd71b6a7", commitID)

	commit, err := repo.GetTreePathLatestCommit(t.Context(), "master", "blame.txt")
	assert.NoError(t, err)
	assert.NotNil(t, commit)
	assert.Equal(t, "45fb6cbc12f970b04eacd5cd4165edd11c8d7376", commit.ID.String())
}

func TestTreeListEntriesRecursiveLimit(t *testing.T) {
	repo, err := OpenRepository(t.Context(), mockRepository("repo1_bare"))
	require.NoError(t, err)
	defer repo.Close()
	tree, err := repo.GetTree(t.Context(), "master")
	require.NoError(t, err)

	entries, truncated, err := tree.ListEntriesRecursiveFast(t.Context(), repo)
	require.NoError(t, err)
	assert.False(t, truncated)
	require.Len(t, entries, 10)
	assert.False(t, entries[0].sized)
	assert.True(t, entries[3].IsDir())
	assert.Equal(t, "foo/bar", entries[3].Name())

	entries, truncated, err = tree.ListEntriesRecursiveWithSizeLimit(t.Context(), repo, 10, 4096)
	require.NoError(t, err)
	assert.False(t, truncated)
	require.Len(t, entries, 10)
	assert.True(t, entries[0].sized)
	assert.EqualValues(t, 6, entries[0].size)

	entries, truncated, err = tree.ListEntriesRecursiveWithSizeLimit(t.Context(), repo, 9, 4096)
	require.NoError(t, err)
	assert.True(t, truncated)
	assert.Len(t, entries, 9)

	entries, truncated, err = tree.ListEntriesRecursiveWithSizeLimit(t.Context(), repo, 10, 100)
	require.NoError(t, err)
	assert.True(t, truncated)
	assert.Len(t, entries, 1)
}
