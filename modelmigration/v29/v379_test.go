// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddRepositoryArtifactPolicy(t *testing.T) {
	type Repository struct {
		ID int64 `xorm:"pk"`
	}
	x, cleanup := migrationtest.PrepareTestEnv(t, 0, new(Repository))
	defer cleanup()
	if x == nil || t.Failed() {
		return
	}
	_, err := x.Insert(&Repository{ID: 1})
	require.NoError(t, err)
	require.NoError(t, AddRepositoryArtifactPolicy(t.Context(), x))
	var disabled bool
	has, err := x.SQL("SELECT disable_action_artifacts FROM repository WHERE id = ?", 1).Get(&disabled)
	require.NoError(t, err)
	require.True(t, has)
	assert.False(t, disabled)
}
