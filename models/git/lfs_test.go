// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git_test

import (
	"bytes"
	"context"
	"strconv"
	"testing"
	"time"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/lfs"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIterateLFSMetaObjectsForRepoUpdatesDoNotSkip(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	ctx := t.Context()
	repo, err := repo_model.GetRepositoryByOwnerAndName(ctx, "user2", "repo1")
	assert.NoError(t, err)

	defer test.MockVariableValue(&setting.Database.IterateBufferSize, 1)()

	created := make([]*git_model.LFSMetaObject, 0, 3)
	for i := range 3 {
		content := []byte("gitea-lfs-" + strconv.Itoa(i))
		pointer, err := lfs.GeneratePointer(bytes.NewReader(content))
		assert.NoError(t, err)

		meta, err := git_model.NewLFSMetaObject(ctx, repo.ID, pointer)
		assert.NoError(t, err)
		created = append(created, meta)
	}

	iterated := make([]int64, 0, len(created))
	cutoff := time.Now().Add(24 * time.Hour)
	iterErr := git_model.IterateLFSMetaObjectsForRepo(ctx, repo.ID, func(ctx context.Context, meta *git_model.LFSMetaObject, count int64) error {
		iterated = append(iterated, meta.ID)
		_, err := db.GetEngine(ctx).ID(meta.ID).Cols("updated_unix").Update(&git_model.LFSMetaObject{
			UpdatedUnix: timeutil.TimeStamp(time.Now().Unix()),
		})
		return err
	}, &git_model.IterateLFSMetaObjectsForRepoOptions{
		OlderThan:               timeutil.TimeStamp(cutoff.Unix()),
		UpdatedLessRecentlyThan: timeutil.TimeStamp(cutoff.Unix()),
	})
	assert.NoError(t, iterErr)

	expected := []int64{created[0].ID, created[1].ID, created[2].ID}
	assert.Equal(t, expected, iterated)
}

func TestGetLFSMetaObjectsByOids(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	ctx := t.Context()
	repo1, err := repo_model.GetRepositoryByOwnerAndName(ctx, "user2", "repo1")
	require.NoError(t, err)
	repo2, err := repo_model.GetRepositoryByOwnerAndName(ctx, "user2", "repo2")
	require.NoError(t, err)

	// Empty and blank-only slices return an empty map without error.
	emptyRes, err := git_model.GetLFSMetaObjectsByOids(ctx, repo1.ID, nil)
	require.NoError(t, err)
	assert.Empty(t, emptyRes)

	blankRes, err := git_model.GetLFSMetaObjectsByOids(ctx, repo1.ID, []string{"", ""})
	require.NoError(t, err)
	assert.Empty(t, blankRes)

	// Insert more than db.DefaultMaxInSize objects into repo1 to exercise chunked IN queries.
	total := db.DefaultMaxInSize + 5
	oids := make([]string, 0, total+3)
	expectedSizes := make(map[string]int64, total)
	for i := range total {
		content := []byte("gitea-lfs-batch-" + strconv.Itoa(i))
		pointer, err := lfs.GeneratePointer(bytes.NewReader(content))
		require.NoError(t, err)

		meta, err := git_model.NewLFSMetaObject(ctx, repo1.ID, pointer)
		require.NoError(t, err)
		oids = append(oids, meta.Oid)
		expectedSizes[meta.Oid] = meta.Size
	}

	// Insert an object into a different repository to verify repo isolation.
	otherPtr, err := lfs.GeneratePointer(bytes.NewReader([]byte("other-repo-lfs-object")))
	require.NoError(t, err)
	otherMeta, err := git_model.NewLFSMetaObject(ctx, repo2.ID, otherPtr)
	require.NoError(t, err)

	// Include duplicate, missing, blank, and other-repo OIDs in the request.
	queryOids := append(oids, oids[0], "", "0000000000000000000000000000000000000000000000000000000000000000", otherMeta.Oid)
	got, err := git_model.GetLFSMetaObjectsByOids(ctx, repo1.ID, queryOids)
	require.NoError(t, err)
	require.Len(t, got, total)
	for oid, size := range expectedSizes {
		meta, ok := got[oid]
		require.True(t, ok, "missing oid %s", oid)
		assert.Equal(t, size, meta.Size)
		assert.Equal(t, repo1.ID, meta.RepositoryID)
	}
	assert.NotContains(t, got, otherMeta.Oid)
}
