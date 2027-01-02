// Copyright 2027 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/require"
)

func TestAddUniqueStopwatchIndex(t *testing.T) {
	type Stopwatch struct {
		ID          int64 `xorm:"pk autoincr"`
		IssueID     int64 `xorm:"INDEX"`
		UserID      int64 `xorm:"INDEX"`
		CreatedUnix int64
	}

	x, cleanup := migrationtest.PrepareTestEnv(t, 0, new(Stopwatch))
	defer cleanup()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert(
		&Stopwatch{IssueID: 1, UserID: 1, CreatedUnix: 100},
		&Stopwatch{IssueID: 1, UserID: 1, CreatedUnix: 101},
		&Stopwatch{IssueID: 2, UserID: 1, CreatedUnix: 102},
		&Stopwatch{IssueID: 1, UserID: 2, CreatedUnix: 103},
		&Stopwatch{IssueID: 1, UserID: 1, CreatedUnix: 104},
	)
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, AddUniqueStopwatchIndex(t.Context(), x))
		var stopwatches []Stopwatch
		require.NoError(t, x.Asc("id").Find(&stopwatches))
		require.Equal(t, []Stopwatch{
			{ID: 1, IssueID: 1, UserID: 1, CreatedUnix: 100},
			{ID: 3, IssueID: 2, UserID: 1, CreatedUnix: 102},
			{ID: 4, IssueID: 1, UserID: 2, CreatedUnix: 103},
		}, stopwatches)
	}
	_, err = x.Insert(&Stopwatch{IssueID: 1, UserID: 1})
	require.Error(t, err)
}
