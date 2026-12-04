// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddCommitStatusRepoUpdatedIndex(t *testing.T) {
	type CommitStatus struct {
		ID          int64  `xorm:"pk autoincr"`
		RepoID      int64  `xorm:"UNIQUE(repo_sha_index)"`
		SHA         string `xorm:"VARCHAR(64) NOT NULL INDEX UNIQUE(repo_sha_index)"`
		UpdatedUnix int64  `xorm:"INDEX"`
	}

	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(CommitStatus))
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}

	require.NoError(t, AddCommitStatusRepoUpdatedIndex(t.Context(), x))

	tables, err := x.DBMetas()
	require.NoError(t, err)
	var indexes [][]string
	for _, table := range tables {
		if table.Name == "commit_status" {
			for _, index := range table.Indexes {
				indexes = append(indexes, index.Cols)
			}
		}
	}
	assert.Contains(t, indexes, []string{"repo_id", "updated_unix"})
	assert.Contains(t, indexes, []string{"updated_unix"}, "existing indexes are kept")
	assert.Contains(t, indexes, []string{"repo_id", "sha"}, "existing indexes are kept")
}
