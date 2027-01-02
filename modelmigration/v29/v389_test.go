// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"os"
	"testing"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modelmigration/migrationtest"
	"gitea.dev/modules/git/gitrepo"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetLegacyWikiFileTitleFormat(t *testing.T) {
	type Repository struct {
		ID        int64
		OwnerName string
		Name      string
	}
	type RepoUnit struct {
		ID     int64
		RepoID int64
		Type   int
		Config string `xorm:"TEXT"`
	}

	x, cleanup := migrationtest.PrepareTestEnv(t, 0, new(Repository), new(RepoUnit))
	defer cleanup()
	if x == nil || t.Failed() {
		return
	}
	defer test.MockVariableValue(&setting.RepoRootPath, t.TempDir())()

	migrationtest.InsertBeansWithExplicitIDs(t, "repository",
		Repository{ID: 1, OwnerName: "owner", Name: "legacy"},
		Repository{ID: 2, OwnerName: "owner", Name: "no-wiki"},
		Repository{ID: 3, OwnerName: "owner", Name: "configured"})
	_, err := x.Insert([]RepoUnit{
		{RepoID: 1, Type: 5, Config: "{}"},
		{RepoID: 1, Type: 1, Config: "{}"},
		{RepoID: 2, Type: 5},
		{RepoID: 3, Type: 5, Config: `{"FileTitleFormat":"v2"}`},
	})
	require.NoError(t, err)
	for _, name := range []string{"legacy", "configured"} {
		require.NoError(t, os.MkdirAll(gitrepo.RepoLocalPath(base.LegacyWikiGitRepo("owner", name)), 0o755))
	}

	require.NoError(t, SetLegacyWikiFileTitleFormat(t.Context(), x))
	require.NoError(t, SetLegacyWikiFileTitleFormat(t.Context(), x))

	var configs []string
	require.NoError(t, x.Table("repo_unit").Asc("id").Cols("config").Find(&configs))
	assert.Equal(t, []string{`{"FileTitleFormat":"v1"}`, "{}", "", `{"FileTitleFormat":"v2"}`}, configs)
}
