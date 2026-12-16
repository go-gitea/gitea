// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddOrgGroups(t *testing.T) {
	type Repository struct {
		ID        int64  `xorm:"pk autoincr"`
		OwnerID   int64  `xorm:"UNIQUE(s) index"`
		LowerName string `xorm:"UNIQUE(s) INDEX NOT NULL"`
		Name      string `xorm:"INDEX NOT NULL"`
	}

	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(Repository))
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert(&Repository{OwnerID: 3, LowerName: "repo3", Name: "repo3"})
	require.NoError(t, err)

	require.NoError(t, AddOrgGroups(t.Context(), x))

	type RepositoryAfter struct {
		ID        int64
		GroupID   int64
		GroupPath string
	}
	var repos []RepositoryAfter
	require.NoError(t, x.Table("repository").Find(&repos))
	require.Len(t, repos, 1)
	assert.Zero(t, repos[0].GroupID)
	assert.Empty(t, repos[0].GroupPath)

	_, err = x.Insert(&orgGroupV382{OwnerID: 3, LowerName: "a", Name: "A"})
	require.NoError(t, err)
	_, err = x.Insert(&orgGroupV382{OwnerID: 3, LowerName: "a", Name: "a"})
	assert.Error(t, err, "sibling group names must be unique")
	_, err = x.Insert(&orgGroupRedirectV382{OwnerID: 3, LowerName: "old", GroupID: 1})
	require.NoError(t, err)
}
