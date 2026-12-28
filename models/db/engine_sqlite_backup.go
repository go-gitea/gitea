// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

//go:build !sqlite_mattn

package db

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"gitea.dev/modules/setting"
)

// BackupSQLiteDatabase writes a consistent snapshot of the open SQLite
// database to dstPath. It checkpoints the engine's WAL into the main file,
// then copies that file. The copy is a complete database, so restoring it
// does not depend on SQL functions such as unistr() that older sqlite3
// shells do not provide.
//
// The modernc connection type that implements sqlite3_serialize and
// sqlite3_backup is not part of the driver's public API. A second database
// connection also sees a different WAL and can miss frames this connection
// has not checkpointed, so the snapshot is the engine's own file after
// PRAGMA wal_checkpoint(TRUNCATE).
func BackupSQLiteDatabase(ctx context.Context, dstPath string) error {
	if xormEngine == nil {
		return errors.New("database engine is not initialized")
	}
	if !setting.Database.Type.IsSQLite3() {
		return fmt.Errorf("database type %s is not sqlite3", setting.Database.Type)
	}
	dbPath := setting.Database.Path
	if dbPath == "" {
		return errors.New("sqlite database path is empty")
	}

	if _, err := xormEngine.DB().ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return fmt.Errorf("BackupSQLiteDatabase: %w", err)
	}

	src, err := os.Open(dbPath)
	if err != nil {
		return fmt.Errorf("BackupSQLiteDatabase: %w", err)
	}
	defer src.Close()

	dst, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("BackupSQLiteDatabase: %w", err)
	}
	defer dst.Close()

	if _, err := io.Copy(dst, src); err != nil {
		return fmt.Errorf("BackupSQLiteDatabase: %w", err)
	}
	if err := dst.Close(); err != nil {
		return fmt.Errorf("BackupSQLiteDatabase: %w", err)
	}
	return nil
}
