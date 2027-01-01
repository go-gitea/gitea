// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"gitea.dev/modules/dump"
	"gitea.dev/modules/setting"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddSQLiteDatabaseFile(t *testing.T) {
	oldType := setting.Database.Type
	oldPath := setting.Database.Path
	oldAppData := setting.AppDataPath
	oldBackup := backupSQLiteDatabase
	t.Cleanup(func() {
		setting.Database.Type = oldType
		setting.Database.Path = oldPath
		setting.AppDataPath = oldAppData
		backupSQLiteDatabase = oldBackup
	})
	// Copy bytes only as a stand-in for the consistent backup. The real
	// implementation is covered by models/db.TestBackupSQLiteDatabase.
	backupSQLiteDatabase = func(_ context.Context, dstPath string) error {
		src := setting.Database.Path
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return os.WriteFile(dstPath, data, 0o600)
	}

	tmpDir := t.TempDir()
	appData := filepath.Join(tmpDir, "data")
	require.NoError(t, os.Mkdir(appData, 0o755))
	setting.AppDataPath = appData

	archiveEntries := func(t *testing.T) map[string][]byte {
		t.Helper()
		var buf bytes.Buffer
		dumper, err := dump.NewDumper(t.Context(), "zip", &buf)
		require.NoError(t, err)
		require.NoError(t, addSQLiteDatabaseFile(t.Context(), dumper, t.TempDir()))
		require.NoError(t, dumper.Close())
		reader, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		require.NoError(t, err)
		entries := make(map[string][]byte, len(reader.File))
		for _, file := range reader.File {
			opened, err := file.Open()
			require.NoError(t, err)
			body, err := io.ReadAll(opened)
			require.NoError(t, opened.Close())
			require.NoError(t, err)
			entries[file.Name] = body
		}
		return entries
	}

	t.Run("OutsideDataDir", func(t *testing.T) {
		dbPath := filepath.Join(tmpDir, "gitea.db")
		require.NoError(t, os.WriteFile(dbPath, []byte("sqlite"), 0o644))
		setting.Database.Type = setting.DatabaseTypeSQLite3
		setting.Database.Path = dbPath
		assert.Equal(t, map[string][]byte{"data/gitea.db": []byte("sqlite")}, archiveEntries(t))
	})

	t.Run("InsideDataDir", func(t *testing.T) {
		dbPath := filepath.Join(appData, "gitea.db")
		require.NoError(t, os.WriteFile(dbPath, []byte("sqlite"), 0o644))
		setting.Database.Type = setting.DatabaseTypeSQLite3
		setting.Database.Path = dbPath
		assert.Empty(t, archiveEntries(t))
	})

	t.Run("NotSQLite", func(t *testing.T) {
		setting.Database.Type = "postgres"
		setting.Database.Path = filepath.Join(tmpDir, "gitea.db")
		assert.Empty(t, archiveEntries(t))
	})

	t.Run("Missing", func(t *testing.T) {
		setting.Database.Type = setting.DatabaseTypeSQLite3
		setting.Database.Path = filepath.Join(tmpDir, "missing.db")
		var buf bytes.Buffer
		dumper, err := dump.NewDumper(t.Context(), "zip", &buf)
		require.NoError(t, err)
		t.Cleanup(func() { _ = dumper.Close() })
		err = addSQLiteDatabaseFile(t.Context(), dumper, t.TempDir())
		require.Error(t, err)
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
}
