// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mirror

import (
	"testing"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMirrorMissingRepo(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	pushMirror := &repo_model.PushMirror{RepoID: unittest.NonexistentID}
	pullMirror := &repo_model.Mirror{RepoID: unittest.NonexistentID}
	require.NoError(t, db.Insert(t.Context(), pushMirror, pullMirror))

	assert.False(t, SyncPushMirror(t.Context(), pushMirror.ID))
	assert.False(t, SyncPullMirror(t.Context(), pullMirror.RepoID))
	assert.ErrorIs(t, UpdateAddress(t.Context(), nil, pullMirror, "https://example.com/repo.git"), util.ErrNotExist)
	assert.ErrorIs(t, DeleteRepoPushMirrorByID(t.Context(), pushMirror.RepoID, pushMirror.ID), util.ErrNotExist)
}
