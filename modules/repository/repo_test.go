// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"strings"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSyncReleasesWithTagsWithoutDate(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

	repoPath := t.TempDir()
	_, err := git.ForceFastImportWithInit(ctx, repoPath, []git.FastImportCommit{{
		Ref:   "refs/heads/main",
		Files: []git.FastImportFile{{Path: "README.md", Content: "readme"}},
	}})
	require.NoError(t, err)

	// Like "v2.6.11-tree" in the Linux kernel: an annotated tag without a tagger line that points to a tree.
	// ForceFastImport only writes commits, so the tag object itself has to be written by hand.
	treeID, _, runErr := gitcmd.NewCommand("rev-parse", "refs/heads/main^{tree}").WithDir(repoPath).RunStdString(ctx)
	require.NoError(t, runErr)
	tagContent := "object " + strings.TrimSpace(treeID) + "\ntype tree\ntag v1.0-tree\n\ntag without tagger\n"
	tagID, _, runErr := gitcmd.NewCommand("hash-object", "-t", "tag", "-w", "--stdin", "--literally").WithDir(repoPath).WithStdinBytes(tagContent).RunStdString(ctx)
	require.NoError(t, runErr)
	require.NoError(t, gitcmd.NewCommand("update-ref", "refs/tags/v1.0-tree").AddDynamicArguments(strings.TrimSpace(tagID)).WithDir(repoPath).RunWithStderr(ctx))

	gitRepo, err := git.OpenRepositoryLocal(ctx, repoPath)
	require.NoError(t, err)
	defer gitRepo.Close()

	_, err = SyncReleasesWithTags(ctx, repo, gitRepo)
	require.NoError(t, err)

	release := unittest.AssertExistsAndLoadBean(t, &repo_model.Release{RepoID: repo.ID, TagName: "v1.0-tree"})
	assert.Zero(t, release.CreatedUnix)
	assert.Zero(t, release.PublishedUnix)
}

func Test_calcSync(t *testing.T) {
	gitTags := []*git.Tag{
		/*{
			Name: "v0.1.0-beta", //deleted tag
			Object: git.MustIDFromString(""),
		},
		{
			Name: "v0.1.1-beta", //deleted tag but release should not be deleted because it's a release
			Object: git.MustIDFromString(""),
		},
		*/
		{
			Name:   "v1.0.0", // keep as before
			Object: git.MustIDFromString("1006e6e13c73ad3d9e2d5682ad266b5016523485"),
		},
		{
			Name:   "v1.1.0", // retagged with new commit id
			Object: git.MustIDFromString("bbdb7df30248e7d4a26a909c8d2598a152e13868"),
		},
		{
			Name:   "v1.2.0", // new tag
			Object: git.MustIDFromString("a5147145e2f24d89fd6d2a87826384cc1d253267"),
		},
	}

	dbReleases := []*shortRelease{
		{
			ID:      1,
			TagName: "v0.1.0-beta",
			Sha1:    "244758d7da8dd1d9e0727e8cb7704ed4ba9a17c3",
			IsTag:   true,
		},
		{
			ID:      2,
			TagName: "v0.1.1-beta",
			Sha1:    "244758d7da8dd1d9e0727e8cb7704ed4ba9a17c3",
			IsTag:   false,
		},
		{
			ID:      3,
			TagName: "v1.0.0",
			Sha1:    "1006e6e13c73ad3d9e2d5682ad266b5016523485",
		},
		{
			ID:      4,
			TagName: "v1.1.0",
			Sha1:    "53ab18dcecf4152b58328d1f47429510eb414d50",
		},
	}

	inserts, deletes, updates := calcSync(gitTags, dbReleases)
	if assert.Len(t, inserts, 1, "inserts") {
		assert.Equal(t, *gitTags[2], *inserts[0], "inserts equal")
	}

	if assert.Len(t, deletes, 1, "deletes") {
		assert.EqualValues(t, 1, deletes[0], "deletes equal")
	}

	if assert.Len(t, updates, 1, "updates") {
		assert.Equal(t, *gitTags[1], *updates[0], "updates equal")
	}
}
