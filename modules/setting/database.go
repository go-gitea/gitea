// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"path/filepath"
	"time"
)

var (
	// SupportedDatabaseTypes includes all XORM supported databases type, sqlite3 maybe added by the tag-controlled drivers
	SupportedDatabaseTypes = []string{"mysql", "postgres", "mssql"}
	// DatabaseTypeNames contains the friendly names for all database types
	DatabaseTypeNames = map[string]string{"mysql": "MySQL", "postgres": "PostgreSQL", "mssql": "MSSQL", DatabaseTypeSQLite3: "SQLite3"}

	// Database holds the database settings
	Database = defaultDatabaseSettings()
)

type databaseSettings struct {
	Type               DatabaseType `ini:"DB_TYPE"`
	Host               string
	Name               string
	User               string
	Passwd             string
	SSLMode            string
	CharsetCollation   string
	Schema             string
	Path               string
	SQLiteBusyTimeout  int    `ini:"SQLITE_TIMEOUT"`
	SQLiteJournalMode  string `ini:"SQLITE_JOURNAL_MODE"`
	IterateBufferSize  int
	LogSQL             bool
	DBConnectRetries   int           `ini:"DB_RETRIES"`
	DBConnectBackoff   time.Duration `ini:"DB_RETRY_BACKOFF" zero:"allowed"`
	MaxIdleConns       int
	ConnMaxLifetime    time.Duration `zero:"allowed"`
	MaxOpenConns       int
	AutoMigration      bool
	SlowQueryThreshold time.Duration `zero:"allowed"`
}

func defaultDatabaseSettings() databaseSettings {
	return withDefaults(databaseSettings{}, "database")
}

// LoadDBSetting loads the database settings
func LoadDBSetting() {
	loadDBSetting(CfgProvider)
}

func loadDBSetting(rootCfg ConfigProvider) {
	Database = defaultDatabaseSettings()
	Database.Path = filepath.Join(AppDataPath, "gitea.db")
	if DatabaseType(rootCfg.Section("database").Key("DB_TYPE").String()).IsMySQL() {
		Database.ConnMaxLifetime = 3 * time.Second
	}
	mustMapSetting(rootCfg, "database", &Database)

	// mattn driver isn't really affected by this timeout, but other drivers are affected
	// the default value was 500 (0.5s), to avoid breaking existing users, make sure the timeout is long enough (at least, 5 seconds)
	if Database.SQLiteBusyTimeout < 5000 {
		Database.SQLiteBusyTimeout = defaultDatabaseSettings().SQLiteBusyTimeout
	}
}

// DatabaseType FIXME: it is also used directly with "schemas.DBType", so the names must be consistent
type DatabaseType string

const DatabaseTypeSQLite3 = "sqlite3"

func (t DatabaseType) IsSQLite3() bool {
	return t == DatabaseTypeSQLite3
}

func (t DatabaseType) IsMySQL() bool {
	return t == "mysql"
}

func (t DatabaseType) IsMSSQL() bool {
	return t == "mssql"
}

func (t DatabaseType) IsPostgreSQL() bool {
	return t == "postgres"
}
