// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v30

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepairLegacyColumns(t *testing.T) {
	type Label struct {
		ID    int64 `xorm:"pk autoincr"`
		OrgID *int64
	}
	type LFSMetaObject struct {
		ID          int64 `xorm:"pk autoincr"`
		UpdatedUnix *int64
	}
	type Review struct {
		ID               int64 `xorm:"pk autoincr"`
		Type             string
		OriginalAuthorID *int64
	}
	type User struct {
		ID               int64 `xorm:"pk autoincr"`
		KeepEmailPrivate *bool
	}
	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(Label), new(LFSMetaObject), new(Review), new(User))
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert(new(Label), new(LFSMetaObject), &Review{Type: "22"}, new(User))
	require.NoError(t, err)
	require.NoError(t, RepairLegacyColumns(t.Context(), x))
	for table, cond := range map[string]string{
		"label":           "org_id = 0",
		"lfs_meta_object": "updated_unix = 0",
		"review":          "type = 22 AND original_author_id = 0",
		"user":            "keep_email_private = '0'",
	} {
		count, err := x.Table(table).Where(cond).Count()
		require.NoError(t, err)
		assert.EqualValues(t, 1, count, table)
	}
}
