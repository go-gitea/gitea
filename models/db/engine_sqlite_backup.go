// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

//go:build !sqlite_mattn

package db

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"gitea.dev/modules/setting"

	"modernc.org/sqlite"
)

// BackupSQLiteDatabase writes a consistent snapshot of the open SQLite
// database to dstPath. sqlite.Backup.Step uses sqlite3_backup on the engine's
// own connection, so the snapshot includes WAL frames that connection has not
// checkpointed. Opening the database file again sees a different connection
// and can miss those frames. Copying the file after
// PRAGMA wal_checkpoint(TRUNCATE) also drops frames another connection still
// holds. The result is a complete database file, so restoring it does not
// depend on SQL functions such as unistr() that older sqlite3 shells do not
// provide.
func BackupSQLiteDatabase(ctx context.Context, dstPath string) error {
	if xormEngine == nil {
		return errors.New("database engine is not initialized")
	}
	if !setting.Database.Type.IsSQLite3() {
		return fmt.Errorf("database type %s is not sqlite3", setting.Database.Type)
	}

	conn, err := xormEngine.DB().Conn(ctx)
	if err != nil {
		return fmt.Errorf("BackupSQLiteDatabase: %w", err)
	}
	defer conn.Close()

	if err := conn.Raw(func(driverConn any) error {
		source, ok := driverConn.(sqliteBackupConn)
		if !ok {
			return errors.New("sqlite backup requires the modernc.org/sqlite driver")
		}
		backup, err := source.NewBackup("file:" + url.PathEscape(dstPath))
		if err != nil {
			return err
		}
		// Step(-1) copies every remaining page. false means SQLITE_DONE.
		_, stepErr := backup.Step(-1)
		// Finish releases the backup and reports sqlite3_backup_finish errors.
		if err := backup.Finish(); err != nil {
			return errors.Join(stepErr, err)
		}
		return stepErr
	}); err != nil {
		return fmt.Errorf("BackupSQLiteDatabase: %w", err)
	}
	return nil
}

// sqliteBackupConn is the public backup entry on modernc.org/sqlite.Conn.
// database/sql exposes that connection only through Raw, so the method is
// matched structurally.
type sqliteBackupConn interface {
	NewBackup(dstURI string) (*sqlite.Backup, error)
}
