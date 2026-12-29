// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// Migrations settings
var Migrations = withDefaults(struct {
	MaxAttempts        int
	RetryBackoff       int
	SSHHostKeyChecking string `enum:"accept-new,yes,no"`
	SkipTLSVerify      bool
	SSHCommand         string
}{}, "migrations")

var defaultMigrations = Migrations

func loadMigrationsFrom(rootCfg ConfigProvider) {
	Migrations = defaultMigrations
	mustMapSetting(rootCfg, "migrations", &Migrations)
}
