// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

//go:build !sqlite_mattn

package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"gitea.dev/modules/setting"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm"
)

func TestBackupSQLiteDatabase(t *testing.T) {
	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "gitea.db")
	dstPath := filepath.Join(tmpDir, "backup.db")

	oldEngine := xormEngine
	oldType := setting.Database.Type
	oldPath := setting.Database.Path
	t.Cleanup(func() {
		if xormEngine != nil && xormEngine != oldEngine {
			_ = xormEngine.Close()
		}
		xormEngine = oldEngine
		setting.Database.Type = oldType
		setting.Database.Path = oldPath
	})

	engine, err := xorm.NewEngine(sqlDriverSQLite3, "file:"+srcPath+"?_txlock=immediate")
	require.NoError(t, err)
	xormEngine = engine
	setting.Database.Type = setting.DatabaseTypeSQLite3
	setting.Database.Path = srcPath

	_, err = engine.Exec("CREATE TABLE item (id INTEGER PRIMARY KEY, name TEXT)")
	require.NoError(t, err)
	_, err = engine.Exec("INSERT INTO item (name) VALUES (?)", "kept")
	require.NoError(t, err)

	require.NoError(t, BackupSQLiteDatabase(t.Context(), dstPath))

	// A later write must not appear in a backup that already finished.
	_, err = engine.Exec("INSERT INTO item (name) VALUES (?)", "later")
	require.NoError(t, err)

	info, err := os.Stat(dstPath)
	require.NoError(t, err)
	assert.Greater(t, info.Size(), int64(0))

	restored, err := sql.Open(sqlDriverSQLite3, "file:"+dstPath+"?mode=ro")
	require.NoError(t, err)
	t.Cleanup(func() { _ = restored.Close() })

	var count int
	require.NoError(t, restored.QueryRow("SELECT COUNT(*) FROM item").Scan(&count))
	assert.Equal(t, 1, count)
	var name string
	require.NoError(t, restored.QueryRow("SELECT name FROM item").Scan(&name))
	assert.Equal(t, "kept", name)
}
