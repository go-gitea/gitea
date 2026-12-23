// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git_test

import (
	"bytes"
	"context"
	"fmt"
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
	assert.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	// more objects than one IN chunk, to cover chunked queries
	defer test.MockVariableValue(&db.DefaultMaxInSize, 3)()
	total := db.DefaultMaxInSize*2 + 1
	metas := make([]*git_model.LFSMetaObject, 0, total)
	oids := make([]string, 0, total)
	for i := range total {
		oid := fmt.Sprintf("%064x", i+1)
		metas = append(metas, &git_model.LFSMetaObject{Pointer: lfs.Pointer{Oid: oid, Size: int64(i + 1)}, RepositoryID: 1})
		oids = append(oids, oid)
	}
	otherRepoOid := fmt.Sprintf("%064x", total+1)
	metas = append(metas, &git_model.LFSMetaObject{Pointer: lfs.Pointer{Oid: otherRepoOid, Size: 1}, RepositoryID: 2})
	assert.NoError(t, db.Insert(ctx, metas))

	got, err := git_model.GetLFSMetaObjectsByOids(ctx, 1, nil)
	assert.NoError(t, err)
	assert.Empty(t, got)

	// duplicate, empty, missing and other-repo OIDs are ignored
	query := append([]string{oids[0], "", fmt.Sprintf("%064x", total+2), otherRepoOid}, oids...)
	got, err = git_model.GetLFSMetaObjectsByOids(ctx, 1, query)
	assert.NoError(t, err)
	assert.Len(t, got, total)
	for i, oid := range oids {
		if assert.Contains(t, got, oid) {
			assert.Equal(t, int64(i+1), got[oid].Size)
			assert.Equal(t, int64(1), got[oid].RepositoryID)
		}
	}
}
