// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// Migrations settings
var Migrations = struct {
	MaxAttempts        int
	RetryBackoff       int
	SkipTLSVerify      bool
	SSHHostKeyChecking string `enum:"accept-new,yes,no"`
	SSHCommand         string
}{
	MaxAttempts:        3,
	RetryBackoff:       3,
	SSHHostKeyChecking: "accept-new",
}

var defaultMigrations = Migrations

func loadMigrationsFrom(rootCfg ConfigProvider) {
	Migrations = defaultMigrations
	mustMapSetting(rootCfg, "migrations", &Migrations)
}
