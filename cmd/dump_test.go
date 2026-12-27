// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cmd

import (
	"archive/zip"
	"bytes"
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
	t.Cleanup(func() {
		setting.Database.Type = oldType
		setting.Database.Path = oldPath
		setting.AppDataPath = oldAppData
	})

	tmpDir := t.TempDir()
	appData := filepath.Join(tmpDir, "data")
	require.NoError(t, os.Mkdir(appData, 0o755))
	setting.AppDataPath = appData

	archiveNames := func(t *testing.T) []string {
		t.Helper()
		var buf bytes.Buffer
		dumper, err := dump.NewDumper(t.Context(), "zip", &buf)
		require.NoError(t, err)
		require.NoError(t, addSQLiteDatabaseFile(dumper))
		require.NoError(t, dumper.Close())
		reader, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		require.NoError(t, err)
		names := make([]string, 0, len(reader.File))
		for _, file := range reader.File {
			names = append(names, file.Name)
		}
		return names
	}

	t.Run("OutsideDataDir", func(t *testing.T) {
		dbPath := filepath.Join(tmpDir, "gitea.db")
		require.NoError(t, os.WriteFile(dbPath, []byte("sqlite"), 0o644))
		setting.Database.Type = setting.DatabaseTypeSQLite3
		setting.Database.Path = dbPath
		assert.Equal(t, []string{"data/gitea.db"}, archiveNames(t))
	})

	t.Run("InsideDataDir", func(t *testing.T) {
		dbPath := filepath.Join(appData, "gitea.db")
		require.NoError(t, os.WriteFile(dbPath, []byte("sqlite"), 0o644))
		setting.Database.Type = setting.DatabaseTypeSQLite3
		setting.Database.Path = dbPath
		assert.Empty(t, archiveNames(t))
	})

	t.Run("NotSQLite", func(t *testing.T) {
		setting.Database.Type = "postgres"
		setting.Database.Path = filepath.Join(tmpDir, "gitea.db")
		assert.Empty(t, archiveNames(t))
	})

	t.Run("Missing", func(t *testing.T) {
		setting.Database.Type = setting.DatabaseTypeSQLite3
		setting.Database.Path = filepath.Join(tmpDir, "missing.db")
		var buf bytes.Buffer
		dumper, err := dump.NewDumper(t.Context(), "zip", &buf)
		require.NoError(t, err)
		t.Cleanup(func() { _ = dumper.Close() })
		err = addSQLiteDatabaseFile(dumper)
		require.Error(t, err)
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
}
