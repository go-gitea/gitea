// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type protectedTagBeforeV379 struct {
	ID          int64 `xorm:"pk autoincr"`
	RepoID      int64
	NamePattern string
	Config      protectedTagConfigV379 `xorm:"extends"`
	CreatedUnix timeutil.TimeStamp
	UpdatedUnix timeutil.TimeStamp
}

func (protectedTagBeforeV379) TableName() string { return "protected_tag" }

func TestMoveTagProtectionConfigToJSON(t *testing.T) {
	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(protectedTagBeforeV379))
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert([]*protectedTagBeforeV379{
		{RepoID: 1, NamePattern: "v*", Config: protectedTagConfigV379{AllowlistUserIDs: []int64{2, -2}, AllowlistTeamIDs: []int64{1}}, CreatedUnix: 123, UpdatedUnix: 456},
		{RepoID: 1, NamePattern: "/rc.+/", CreatedUnix: 123, UpdatedUnix: 456},
	})
	require.NoError(t, err)
	require.NoError(t, MoveTagProtectionConfigToJSON(t.Context(), x))
	require.NoError(t, MoveTagProtectionConfigToJSON(t.Context(), x)) // a retry must keep the migrated config

	var tags []protectedTagV379
	require.NoError(t, x.Asc("id").Find(&tags))
	require.Len(t, tags, 2)
	assert.Equal(t, "v*", tags[0].NamePattern)
	assert.EqualValues(t, 123, tags[0].CreatedUnix)
	assert.EqualValues(t, 456, tags[0].UpdatedUnix)
	assert.JSONEq(t, `{"allowlist_user_ids":[2,-2],"allowlist_team_ids":[1]}`, tags[0].Config)
	assert.JSONEq(t, `{}`, tags[1].Config)

	tables, err := x.DBMetas()
	require.NoError(t, err)
	for _, table := range tables {
		if table.Name == "protected_tag" {
			assert.ElementsMatch(t, []string{"id", "repo_id", "name_pattern", "config", "created_unix", "updated_unix"}, table.ColumnsSeq())
		}
	}
}
