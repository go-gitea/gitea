// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

//go:build !sqlite_mattn

package db

import (
	"context"
	"errors"
	"fmt"
	"os"

	"gitea.dev/modules/setting"
)

// BackupSQLiteDatabase writes a consistent snapshot of the open SQLite
// database to dstPath. sqlite3_serialize reads the engine's own connection,
// including frames that connection has not checkpointed. A second connection,
// including sqlite3_backup of a newly opened file, sees a different database
// and can miss those frames. Copying the main file after
// PRAGMA wal_checkpoint(TRUNCATE) also drops frames another connection still
// holds in the WAL. The result is a complete database file, so restoring it
// does not depend on SQL functions such as unistr() that older sqlite3
// shells do not provide.
//
// modernc.org/sqlite implements Serialize on its connection, but that type is
// not exported. The method is matched structurally through database/sql.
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

	var snapshot []byte
	if err := conn.Raw(func(driverConn any) error {
		source, ok := driverConn.(sqliteSerializeConn)
		if !ok {
			return errors.New("sqlite backup requires the modernc.org/sqlite driver")
		}
		var serializeErr error
		snapshot, serializeErr = source.Serialize()
		return serializeErr
	}); err != nil {
		return fmt.Errorf("BackupSQLiteDatabase: %w", err)
	}
	if len(snapshot) == 0 {
		return errors.New("BackupSQLiteDatabase: sqlite snapshot is empty")
	}
	if err := os.WriteFile(dstPath, snapshot, 0o600); err != nil {
		return fmt.Errorf("BackupSQLiteDatabase: %w", err)
	}
	return nil
}

// sqliteSerializeConn is the part of modernc.org/sqlite's unexported connection
// used by database/sql. The concrete type is not part of the driver's public
// API, so this is a structural match of Serialize.
type sqliteSerializeConn interface {
	Serialize() ([]byte, error)
}
