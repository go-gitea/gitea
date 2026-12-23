// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mirror

import (
	"testing"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSyncMirrorRepositoryNotLoadable(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	pushMirror := &repo_model.PushMirror{RepoID: unittest.NonexistentID, RemoteName: "test"}
	require.NoError(t, db.Insert(t.Context(), pushMirror))
	require.NoError(t, db.Insert(t.Context(), &repo_model.Mirror{RepoID: unittest.NonexistentID}))

	assert.NotPanics(t, func() {
		assert.False(t, SyncPushMirror(t.Context(), pushMirror.ID))
	})
	assert.NotPanics(t, func() {
		assert.False(t, SyncPullMirror(t.Context(), unittest.NonexistentID))
	})
}
