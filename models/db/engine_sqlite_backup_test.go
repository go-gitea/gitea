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
	_, err = engine.Exec("PRAGMA journal_mode=WAL")
	require.NoError(t, err)
	// A second connection commits into the WAL without checkpointing it.
	// The snapshot must come from the engine connection, not from copying
	// the main file or opening the path again.
	other, err := sql.Open(sqlDriverSQLite3, "file:"+srcPath+"?_txlock=immediate")
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close() })
	_, err = other.Exec("INSERT INTO item (name) VALUES (?)", "wal-only")
	require.NoError(t, err)

	require.NoError(t, BackupSQLiteDatabase(t.Context(), dstPath))

	// A later write must not appear in a backup that already finished.
	_, err = engine.Exec("INSERT INTO item (name) VALUES (?)", "later")
	require.NoError(t, err)

	info, err := os.Stat(dstPath)
	require.NoError(t, err)
	assert.Positive(t, info.Size())

	restored, err := sql.Open(sqlDriverSQLite3, "file:"+dstPath+"?mode=ro")
	require.NoError(t, err)
	t.Cleanup(func() { _ = restored.Close() })

	var names []string
	rows, err := restored.Query("SELECT name FROM item ORDER BY id")
	require.NoError(t, err)
	t.Cleanup(func() { _ = rows.Close() })
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		names = append(names, name)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"kept", "wal-only"}, names)
}
