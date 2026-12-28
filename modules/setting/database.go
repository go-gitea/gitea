// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"path/filepath"
	"time"
)

const DefaultSQLiteBusyTimeout = 20 * 1000

var (
	// SupportedDatabaseTypes includes all XORM supported databases type, sqlite3 maybe added by the tag-controlled drivers
	SupportedDatabaseTypes = []string{"mysql", "postgres", "mssql"}
	// DatabaseTypeNames contains the friendly names for all database types
	DatabaseTypeNames = map[string]string{"mysql": "MySQL", "postgres": "PostgreSQL", "mssql": "MSSQL", DatabaseTypeSQLite3: "SQLite3"}

	// Database holds the database settings
	Database = defaultDatabaseSettings()
)

type databaseSettings struct {
	// Database to use. Either "mysql", "postgres", "mssql" or "sqlite3".
	Type DatabaseType `ini:"DB_TYPE" example:"mysql"`

	// Address of the database server or path of its unix socket, not used by "sqlite3". Examples:
	// * mysql: 127.0.0.1:3306 or /var/run/mysqld/mysqld.sock
	// * postgres: 127.0.0.1:5432 or /var/run/postgresql/
	// * mssql: 172.17.0.2:1433
	Host string `example:"127.0.0.1:3306"`

	// Name of the database and the user to connect, not used by "sqlite3"
	Name string `example:"gitea"`
	User string `example:"root"`

	// Use PASSWD = `your password` for quoting if you use special characters in the password.
	Passwd string

	// Whether to encrypt the connection:
	// * mysql: "false" (default), "true" or "skip-verify"
	// * postgres: "disable" (default), "require" or "verify-full"
	SSLMode string

	// Only for "mysql" and "mssql". Empty as default, Gitea will try to find a case-sensitive collation.
	// Don't change it unless you clearly know what you need.
	CharsetCollation string

	// Schema to use, only for "postgres"
	Schema string

	// Path of the database file, only for "sqlite3". Defaults to "{APP_DATA_PATH}/gitea.db"
	Path string `example:""`

	// Query timeout in milliseconds, only for "sqlite3"
	SQLiteBusyTimeout int `ini:"SQLITE_TIMEOUT"`

	// Only for "sqlite3". Defaults to the default of the database (often DELETE), can be used to enable WAL mode.
	// https://www.sqlite.org/pragma.html#pragma_journal_mode
	SQLiteJournalMode string `ini:"SQLITE_JOURNAL_MODE"`

	// For iterate buffer, default is 50
	IterateBufferSize int

	// Show the database generated SQL
	LogSQL bool

	// Maximum number of DB Connect retries
	DBConnectRetries int `ini:"DB_RETRIES"`

	// Backoff time per DB retry (time.Duration)
	DBConnectBackoff time.Duration `ini:"DB_RETRY_BACKOFF" zero:"allowed"`

	// Max idle database connections on connection pool, default is 2
	MaxIdleConns int

	// Database connection max life time, 0 means no limit. Defaults to 3s for "mysql" (See #6804 & #7071 for reasoning)
	ConnMaxLifetime time.Duration `zero:"allowed"`

	// Database maximum number of open connections, default is 0 meaning no maximum
	MaxOpenConns int

	// Whether execute database models migrations automatically
	AutoMigration bool

	// Threshold value (in seconds) beyond which query execution time is logged as a warning in the xorm logger
	SlowQueryThreshold time.Duration `zero:"allowed"`
}

func defaultDatabaseSettings() databaseSettings {
	return databaseSettings{
		SSLMode:            "disable",
		SQLiteBusyTimeout:  DefaultSQLiteBusyTimeout,
		DBConnectRetries:   10,
		DBConnectBackoff:   3 * time.Second,
		MaxIdleConns:       2,
		IterateBufferSize:  50,
		AutoMigration:      true,
		SlowQueryThreshold: 5 * time.Second,
	}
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
		Database.SQLiteBusyTimeout = DefaultSQLiteBusyTimeout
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
