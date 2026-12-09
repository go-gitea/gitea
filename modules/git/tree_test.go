// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/test"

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

func TestTreeResolvesTagAndRejectsBlob(t *testing.T) {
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

	for _, id := range []string{"37991dec2c8e592043f47155ce4808d4580f9123", "3ad28a9149a2864384548f3d17ed7f38014c9e8a", "f1a6cb52b2d16773290cefe49ad0684b50a4f930"} {
		tree, err := repo.GetTree(t.Context(), id)
		require.NoError(t, err)
		assert.Equal(t, "f1a6cb52b2d16773290cefe49ad0684b50a4f930", tree.ID.String())
	}
	_, err = repo.GetTree(t.Context(), "e2129701f1a4d54dc44f03c93bca0a2aec7c5449")
	assert.True(t, IsErrNotExist(err))
}

func TestRepositoryGetTreeLargeCommit(t *testing.T) {
	const messageSize = 8 * 1024 * 1024
	repoFacade, err := ForceFastImportWithInit(t.Context(), t.TempDir(), []FastImportCommit{{Ref: "refs/heads/main", Message: strings.Repeat("x", messageSize)}})
	require.NoError(t, err)
	repo, err := OpenRepository(t.Context(), repoFacade)
	require.NoError(t, err)
	defer repo.Close()

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	tree, err := repo.GetTree(t.Context(), "main")
	runtime.ReadMemStats(&after)
	require.NoError(t, err)
	assert.Equal(t, Sha1ObjectFormat.EmptyTree(), tree.ID)
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(messageSize/4), "the commit message must not be read into memory")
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

	_, err = repo.GetTreePathLatestCommit(t.Context(), "master", "*.txt")
	assert.True(t, IsErrNotExist(err))
}

func TestTreeListEntriesRecursiveLimit(t *testing.T) {
	repoDir := filepath.Join(t.TempDir(), "repo.git")
	require.NoError(t, gitcmd.NewCommand("init", "--bare").AddDynamicArguments(repoDir).RunWithStderr(t.Context()))
	hugeTree := newTree(Sha1ObjectFormat.EmptyTree())
	for range 12 {
		sb := strings.Builder{}
		for i := range 10 {
			_, _ = fmt.Fprintf(&sb, "040000 tree %s\t%d\n", hugeTree.ID, i)
		}
		stdout, _, err := gitcmd.NewCommand("mktree").WithDir(repoDir).WithStdinBytes(sb.String()).RunStdString(t.Context())
		require.NoError(t, err)
		hugeTree = newTree(MustIDFromString(strings.TrimSpace(stdout)))
	}

	repo, err := OpenRepositoryLocal(t.Context(), repoDir)
	require.NoError(t, err)
	defer repo.Close()

	defer test.MockVariableValue(&maxRecursiveEntriesCount, 1000)()
	entries, truncated, err := hugeTree.ListEntriesRecursiveFast(t.Context(), repo)
	require.NoError(t, err)
	assert.True(t, truncated)
	assert.Len(t, entries, 1000)

	entries, truncated, err = hugeTree.ListEntriesRecursiveWithSize(t.Context(), repo)
	require.NoError(t, err)
	assert.True(t, truncated)
	assert.Len(t, entries, 1000)

	entries, truncated, err = hugeTree.ListEntriesRecursiveWithSizeLimit(t.Context(), repo, 1000, 1024)
	require.NoError(t, err)
	assert.True(t, truncated)
	assert.Len(t, entries, 13)

	_, _, err = newTree(MustIDFromString(strings.Repeat("1", 40))).ListEntriesRecursiveFast(t.Context(), repo)
	assert.Error(t, err)
}
