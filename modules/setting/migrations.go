// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

// Migrations settings
var Migrations = struct {
	// Max attempts per http/https request on migrations.
	MaxAttempts int

	// Backoff time per http/https request retry (seconds)
	RetryBackoff int

	// SSH host key verification for SSH migrations and mirrors, known hosts are kept in [git] HOME_PATH/.ssh/known_hosts. One of:
	// "accept-new" (default) - trust a host on first use, reject if its key later changes
	// "yes"                  - strict: the host key must already be known
	// "no"                   - disable host key verification (insecure, MITM risk)
	SSHHostKeyChecking string `enum:"accept-new,yes,no"`

	// Set to true to skip the verification of TLS certificates, it is insecure
	SkipTLSVerify bool

	// The ssh executable used for SSH migrations and mirrors. Empty uses "ssh" from PATH,
	// on Windows falling back to the bundled %SystemRoot%\System32\OpenSSH\ssh.exe.
	SSHCommand string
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
