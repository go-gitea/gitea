// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"gitea.dev/modules/git/gitcmd"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepository_GetRefs(t *testing.T) {
	bareRepo1Path := filepath.Join(testReposDir, "repo1_bare")
	bareRepo1, err := OpenRepositoryLocal(t.Context(), bareRepo1Path)
	assert.NoError(t, err)
	defer bareRepo1.Close()

	refs, err := bareRepo1.GetRefs(t.Context())

	assert.NoError(t, err)
	assert.Len(t, refs, 6)

	expectedRefs := []string{
		BranchPrefix + "branch1",
		BranchPrefix + "branch2",
		BranchPrefix + "master",
		TagPrefix + "test",
		TagPrefix + "signed-tag",
		NotesRef,
	}

	for _, ref := range refs {
		assert.Contains(t, expectedRefs, ref.Name)
	}
}

func TestRepository_GetRefsFiltered(t *testing.T) {
	bareRepo1Path := filepath.Join(testReposDir, "repo1_bare")
	bareRepo1, err := OpenRepositoryLocal(t.Context(), bareRepo1Path)
	assert.NoError(t, err)
	defer bareRepo1.Close()

	refs, err := bareRepo1.GetRefsFiltered(t.Context(), TagPrefix)

	assert.NoError(t, err)
	if assert.Len(t, refs, 2) {
		assert.Equal(t, TagPrefix+"signed-tag", refs[0].Name)
		assert.Equal(t, "tag", refs[0].Type)
		assert.Equal(t, "36f97d9a96457e2bab511db30fe2db03893ebc64", refs[0].Object.String())
		assert.Equal(t, TagPrefix+"test", refs[1].Name)
		assert.Equal(t, "tag", refs[1].Type)
		assert.Equal(t, "3ad28a9149a2864384548f3d17ed7f38014c9e8a", refs[1].Object.String())
	}
}

func TestRepository_ListPullIndexesContaining(t *testing.T) {
	repoPath := t.TempDir()
	require.NoError(t, InitRepositoryLocal(t.Context(), repoPath, true, Sha1ObjectFormat.Name(), "main"))
	repo, err := OpenRepositoryLocal(t.Context(), repoPath)
	require.NoError(t, err)
	defer repo.Close()

	commitAt := func(date string, parents ...string) string {
		cmd := gitcmd.NewCommand("commit-tree").AddOptionValues("-m", "commit")
		for _, parent := range parents {
			cmd.AddOptionValues("-p", parent)
		}
		stdout, _, err := cmd.AddDynamicArguments(Sha1ObjectFormat.EmptyTree().String()).
			WithEnv([]string{
				"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_AUTHOR_DATE=" + date,
				"GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.com", "GIT_COMMITTER_DATE=" + date,
			}).WithRepo(repo).RunStdString(t.Context())
		require.NoError(t, err)
		return strings.TrimSpace(stdout)
	}
	setRef := func(ref, commit string) {
		_, _, err := gitcmd.NewCommand("update-ref").AddDynamicArguments(ref, commit).WithRepo(repo).RunStdString(t.Context())
		require.NoError(t, err)
	}

	base := commitAt("2020-01-01T00:00:00Z")
	head := commitAt("2020-01-02T00:00:00Z", base)
	merge := commitAt("2020-01-03T00:00:00Z", head)
	setRef("refs/pull/1/head", head)
	setRef("refs/pull/2/head", base)
	// newer merge refs that contain the commit too must not take the limit's places
	for index := 3; index < 13; index++ {
		setRef("refs/pull/"+strconv.Itoa(index)+"/merge", merge)
	}

	indexes, err := repo.ListPullIndexesContaining(t.Context(), head, 10)
	require.NoError(t, err)
	assert.Equal(t, []int64{1}, indexes)

	indexes, err = repo.ListPullIndexesContaining(t.Context(), base, 1)
	require.NoError(t, err)
	assert.Equal(t, []int64{1}, indexes)
}
