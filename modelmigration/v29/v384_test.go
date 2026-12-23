// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMoveLatestReleaseIDToReleasesUnit(t *testing.T) {
	type Repository struct {
		ID              int64 `xorm:"pk"`
		LatestReleaseID int64 `xorm:"NOT NULL DEFAULT 0"`
	}
	type RepoUnit struct {
		ID     int64 `xorm:"pk autoincr"`
		RepoID int64
		Type   int
		Config string `xorm:"TEXT"`
	}
	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(Repository), new(RepoUnit))
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert([]*Repository{{ID: 1, LatestReleaseID: 5}, {ID: 2}})
	require.NoError(t, err)
	_, err = x.Insert([]*RepoUnit{{RepoID: 1, Type: 1, Config: "{}"}, {RepoID: 1, Type: 4, Config: "{}"}, {RepoID: 2, Type: 4, Config: "{}"}})
	require.NoError(t, err)
	require.NoError(t, MoveLatestReleaseIDToReleasesUnit(t.Context(), x))
	require.NoError(t, MoveLatestReleaseIDToReleasesUnit(t.Context(), x))

	var configs []string
	require.NoError(t, x.Table("repo_unit").Asc("id").Cols("config").Find(&configs))
	assert.Equal(t, []string{"{}", `{"LatestReleaseID":5}`, "{}"}, configs)
	exists, err := x.Dialect().IsColumnExist(x.DB(), t.Context(), "repository", "latest_release_id")
	require.NoError(t, err)
	assert.False(t, exists)
}
