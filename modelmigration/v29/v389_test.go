// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm/schemas"
)

func TestAddStateReasonToIssue(t *testing.T) {
	type Issue struct {
		ID     int64 `xorm:"pk autoincr"`
		RepoID int64 `xorm:"UNIQUE(repo_index)"`
		Index  int64 `xorm:"UNIQUE(repo_index)"`
	}

	engine, cleanup := migrationtest.PrepareTestEnv(t, 0, new(Issue))
	defer cleanup()
	if engine == nil || t.Failed() {
		return
	}

	_, err := engine.Insert(&Issue{RepoID: 1, Index: 1})
	require.NoError(t, err)
	require.NoError(t, AddStateReasonToIssue(t.Context(), engine))

	table := migrationtest.LoadTableSchemasMap(t, engine)["issue"]
	require.NotNil(t, table)
	for _, name := range []string{"state_reason", "duplicate_issue_id"} {
		column := table.GetColumn(name)
		require.NotNil(t, column)
		assert.False(t, column.Nullable)
		assert.False(t, column.DefaultIsEmpty)
	}
	rows, err := engine.Query("SELECT state_reason, duplicate_issue_id FROM issue")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Empty(t, string(rows[0]["state_reason"]))
	assert.Equal(t, "0", string(rows[0]["duplicate_issue_id"]))

	index := table.Indexes["repo_index"]
	require.NotNil(t, index)
	assert.Equal(t, schemas.UniqueType, index.Type)
	assert.Equal(t, []string{"repo_id", "index"}, index.Cols)
}
