// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddFinalizedToActionRun(t *testing.T) {
	type ActionRun struct {
		ID int64 `xorm:"pk"`
	}
	x, cleanup := migrationtest.PrepareTestEnv(t, 0, new(ActionRun))
	defer cleanup()
	if x == nil || t.Failed() {
		return
	}
	_, err := x.Insert(&ActionRun{ID: 1})
	require.NoError(t, err)
	require.NoError(t, AddFinalizedToActionRun(t.Context(), x))
	var finalized bool
	has, err := x.SQL("SELECT is_finalized FROM action_run WHERE id = ?", 1).Get(&finalized)
	require.NoError(t, err)
	require.True(t, has)
	assert.False(t, finalized)
}
