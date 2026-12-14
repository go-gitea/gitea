// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddStoragePathToRepository(t *testing.T) {
	type Repository struct {
		ID        int64 `xorm:"pk autoincr"`
		OwnerName string
		LowerName string
	}

	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(Repository))
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert(
		&Repository{OwnerName: "User2", LowerName: "repo1"},
		&Repository{OwnerName: "org3", LowerName: "repo3"},
	)
	require.NoError(t, err)
	require.NoError(t, AddStoragePathToRepository(t.Context(), x))

	var paths []string
	require.NoError(t, x.Table("repository").Asc("id").Cols("storage_path").Find(&paths))
	assert.Equal(t, []string{"user2/repo1", "org3/repo3"}, paths)
}
