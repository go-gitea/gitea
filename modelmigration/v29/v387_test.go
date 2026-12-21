// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"os"
	"path/filepath"
	"testing"

	"gitea.dev/modelmigration/migrationtest"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/require"
)

func TestRemoveGitDaemonExportOK(t *testing.T) {
	type Repository struct {
		ID        int64 `xorm:"pk"`
		OwnerName string
		Name      string
	}
	x, cleanup := migrationtest.PrepareTestEnv(t, 0, new(Repository))
	defer cleanup()
	if x == nil || t.Failed() {
		return
	}
	defer test.MockVariableValue(&setting.RepoRootPath, t.TempDir())()
	_, err := x.Insert(&Repository{ID: 1, OwnerName: "Owner", Name: "Repo"})
	require.NoError(t, err)
	dir := filepath.Join(setting.RepoRootPath, "owner", "repo.git")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	marker := filepath.Join(dir, "git-daemon-export-ok")
	require.NoError(t, os.WriteFile(marker, nil, 0o644))

	require.NoError(t, RemoveGitDaemonExportOK(t.Context(), x))
	require.NoFileExists(t, marker)
	require.DirExists(t, dir)
	require.NoError(t, RemoveGitDaemonExportOK(t.Context(), x))
}
