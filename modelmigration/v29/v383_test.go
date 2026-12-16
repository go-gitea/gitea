// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddTeamGroupScope(t *testing.T) {
	type Team struct {
		ID                      int64 `xorm:"pk autoincr"`
		OrgID                   int64 `xorm:"INDEX"`
		LowerName               string
		IncludesAllRepositories bool `xorm:"NOT NULL DEFAULT false"`
	}

	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(Team))
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}
	_, err := x.Insert(&Team{OrgID: 3, LowerName: "owners", IncludesAllRepositories: true})
	require.NoError(t, err)

	require.NoError(t, AddTeamGroupScope(t.Context(), x))

	var scoped []bool
	require.NoError(t, x.Table("team").Cols("is_group_scoped").Find(&scoped))
	assert.Equal(t, []bool{false}, scoped)
	_, err = x.Insert(&teamGroupV383{OrgID: 3, TeamID: 1, GroupID: 1})
	require.NoError(t, err)
	_, err = x.Insert(&teamGroupV383{OrgID: 3, TeamID: 1, GroupID: 1})
	assert.Error(t, err, "a group is assigned to a team once")
}
