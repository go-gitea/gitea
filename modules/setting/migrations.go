// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"strings"

	"gitea.dev/modules/util"
)

// Migrations settings
var Migrations = struct {
	MaxAttempts        int
	RetryBackoff       int
	EgressMode         string
	AllowedHostList    string
	BlockedHostList    string
	SkipTLSVerify      bool   `ini:"SKIP_TLS_VERIFY"`
	SSHHostKeyChecking string `ini:"SSH_HOST_KEY_CHECKING" enum:"accept-new,yes,no"`
	SSHCommand         string `ini:"SSH_COMMAND"`
}{
	MaxAttempts:        3,
	RetryBackoff:       3,
	EgressMode:         "lax",
	SSHHostKeyChecking: "accept-new",
}

var defaultMigrations = Migrations

func loadMigrationsFrom(rootCfg ConfigProvider) {
	Migrations = defaultMigrations
	sec := rootCfg.Section("migrations")
	mustMapSetting(rootCfg, "migrations", &Migrations)

	egressModeSet := sec.HasKey("EGRESS_MODE")
	Migrations.EgressMode = normalizePolicyMode(Migrations.EgressMode)

	deprecatedSetting(rootCfg, "migrations", "ALLOWED_DOMAINS", "migrations", "ALLOWED_HOST_LIST")
	deprecatedSetting(rootCfg, "migrations", "BLOCKED_DOMAINS", "migrations", "BLOCKED_HOST_LIST")
	deprecatedSetting(rootCfg, "migrations", "ALLOW_LOCALNETWORKS", "migrations", "ALLOWED_HOST_LIST")
	if Migrations.AllowedHostList == "" {
		var hosts []string
		for host := range strings.SplitSeq(ConfigSectionKeyString(sec, "ALLOWED_DOMAINS"), ",") {
			if host = strings.TrimSpace(host); host != "" {
				hosts = append(hosts, host+":*")
			}
		}
		if len(hosts) > 0 && !egressModeSet {
			Migrations.EgressMode = "strict" // ALLOWED_DOMAINS allowed only its hosts, on any port
		}
		if ConfigSectionKeyBool(sec, "ALLOW_LOCALNETWORKS") {
			hosts = append(hosts, "private:*", "loopback:*")
		}
		Migrations.AllowedHostList = strings.Join(hosts, ",")
	}
	Migrations.BlockedHostList = util.IfZero(Migrations.BlockedHostList, ConfigSectionKeyString(sec, "BLOCKED_DOMAINS"))
	checkHostList("[migrations] ALLOWED_HOST_LIST", Migrations.AllowedHostList, false)
	checkHostList("[migrations] BLOCKED_HOST_LIST", Migrations.BlockedHostList, true)
}
