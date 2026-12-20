// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReplaceRepositoryIsMirrorWithRepoType(t *testing.T) {
	type Repository struct {
		ID       int64 `xorm:"pk"`
		IsMirror bool  `xorm:"INDEX"`
	}
	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(Repository))
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert([]*Repository{{ID: 1, IsMirror: true}, {ID: 2}, {ID: 3, IsMirror: true}})
	require.NoError(t, err)
	require.NoError(t, ReplaceRepositoryIsMirrorWithRepoType(t.Context(), x))
	require.NoError(t, ReplaceRepositoryIsMirrorWithRepoType(t.Context(), x)) // rerun must be a no-op

	var repoTypes []int
	require.NoError(t, x.Table("repository").Asc("id").Cols("repo_type").Find(&repoTypes))
	assert.Equal(t, []int{1, 0, 1}, repoTypes)
	exists, err := x.Dialect().IsColumnExist(x.DB(), t.Context(), "repository", "is_mirror")
	require.NoError(t, err)
	assert.False(t, exists)
}
