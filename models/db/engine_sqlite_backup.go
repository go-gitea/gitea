// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

//go:build !sqlite_mattn

package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"gitea.dev/modules/setting"

	"modernc.org/sqlite"
)

// BackupSQLiteDatabase writes a consistent snapshot of the open SQLite
// database to dstPath. It opens a second connection to the same file and uses
// sqlite3_backup, which reads a consistent snapshot even while the source
// connection is in use. The result is a complete database file, so restoring
// it does not depend on SQL functions such as unistr() that older sqlite3
// shells do not provide.
func BackupSQLiteDatabase(ctx context.Context, dstPath string) error {
	if xormEngine == nil {
		return errors.New("database engine is not initialized")
	}
	if !setting.Database.Type.IsSQLite3() {
		return fmt.Errorf("database type %s is not sqlite3", setting.Database.Type)
	}
	dsn := xormEngine.DataSourceName()
	if dsn == "" {
		return errors.New("sqlite database source is empty")
	}

	raw, err := sql.Open(sqlDriverSQLite3, dsn)
	if err != nil {
		return err
	}
	defer raw.Close()

	conn, err := raw.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	return conn.Raw(func(driverConn any) error {
		sqliteConn, ok := driverConn.(sqliteBackupConn)
		if !ok {
			return errors.New("sqlite backup requires the modernc.org/sqlite driver")
		}
		backup, err := sqliteConn.NewBackup(dstPath)
		if err != nil {
			return err
		}
		if _, err := backup.Step(-1); err != nil {
			_ = backup.Finish()
			return err
		}
		return backup.Finish()
	})
}

// sqliteBackupConn is the part of modernc.org/sqlite's unexported connection
// used by database/sql. The concrete type is not part of the driver's public
// API, so this is a structural match of NewBackup.
type sqliteBackupConn interface {
	NewBackup(dstURI string) (*sqlite.Backup, error)
}
