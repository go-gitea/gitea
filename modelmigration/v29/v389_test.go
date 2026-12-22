// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/require"
)

func TestAddStateReasonToIssue(t *testing.T) {
	type Issue struct {
		RepoID, Index int64 `xorm:"UNIQUE(repo_index)"`
	}

	engine, cleanup := migrationtest.PrepareTestEnv(t, 0, new(Issue))
	defer cleanup()
	require.NotNil(t, engine)

	_, err := engine.Insert(&Issue{RepoID: 1, Index: 1})
	require.NoError(t, err)
	require.NoError(t, AddStateReasonToIssue(t.Context(), engine))

	count, err := engine.Where("state_reason = '' AND duplicate_issue_id = 0").Count(new(Issue))
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	_, err = engine.Insert(&Issue{RepoID: 1, Index: 1})
	require.Error(t, err)
}
