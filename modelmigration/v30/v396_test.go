// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v30

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"
	"gitea.dev/modelmigration/v29"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFixReactionColumnConstraints(t *testing.T) {
	// Start with the v28 schema and run the same migration as an upgraded instance.
	type Reaction struct {
		ID               int64              `xorm:"pk autoincr"`
		Type             string             `xorm:"INDEX UNIQUE(s) NOT NULL"`
		IssueID          int64              `xorm:"INDEX UNIQUE(s) NOT NULL"`
		CommentID        int64              `xorm:"INDEX UNIQUE(s)"`
		UserID           int64              `xorm:"INDEX UNIQUE(s) NOT NULL"`
		OriginalAuthorID int64              `xorm:"INDEX UNIQUE(s) NOT NULL DEFAULT(0)"`
		OriginalAuthor   string             `xorm:"INDEX UNIQUE(s)"`
		CreatedUnix      timeutil.TimeStamp `xorm:"INDEX created"`
	}
	x, cleanup := migrationtest.PrepareTestEnv(t, 0, new(Reaction))
	defer cleanup()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Exec("INSERT INTO `reaction` (`type`, issue_id, user_id, comment_id, original_author) VALUES (?, ?, ?, NULL, NULL)", "+1", 1, 2)
	require.NoError(t, err)
	_, err = x.Exec("INSERT INTO `reaction` (`type`, issue_id, user_id, comment_id, original_author, created_unix) VALUES (?, 1, 2, 7, ?, 1234)", "+1", "legacy")
	require.NoError(t, err)
	require.NoError(t, v29.AddReleaseIDToReaction(t.Context(), x))
	_, err = x.Exec("INSERT INTO `reaction` (`type`, issue_id, user_id, comment_id, release_id, original_author) VALUES (?, 0, 3, 0, 42, ?)", "heart", "imported")
	require.NoError(t, err)

	for range 2 {
		require.NoError(t, FixReactionColumnConstraints(t.Context(), x))
	}

	table := migrationtest.LoadTableSchemasMap(t, x)["reaction"]
	assert.False(t, table.GetColumn("comment_id").Nullable)
	assert.False(t, table.GetColumn("original_author").Nullable)
	assert.Equal(t, "''", table.GetColumn("original_author").Default)
	_, err = x.Exec("INSERT INTO `reaction` (`type`, issue_id, user_id, comment_id) VALUES (?, 1, 4, 0)", "+1")
	require.NoError(t, err)
	n, err := x.Where("comment_id = 0 AND original_author = '' AND issue_id = 1").Count(new(Reaction))
	require.NoError(t, err)
	assert.EqualValues(t, 2, n)
	found, err := x.Where("release_id = 42 AND original_author = ?", "imported").Exist(new(Reaction))
	require.NoError(t, err)
	assert.True(t, found)
	found, err = x.Where("comment_id = 7 AND original_author = ? AND created_unix = 1234", "legacy").Exist(new(Reaction))
	require.NoError(t, err)
	assert.True(t, found)

	// The normalized legacy reaction must still participate in the unique index.
	_, err = x.Exec("INSERT INTO `reaction` (`type`, issue_id, user_id, comment_id) VALUES (?, 1, 2, 0)", "+1")
	require.Error(t, err)
}
