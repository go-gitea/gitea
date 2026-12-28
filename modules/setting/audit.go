// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"strings"
	"time"

	"gitea.dev/modules/log"
)

type AuditRecordOutput string

const (
	AuditRecordOutputDisabled AuditRecordOutput = "disabled"
	AuditRecordOutputDatabase AuditRecordOutput = "database"
)

var Audit = struct {
	// Where security relevant events are recorded: "disabled" or "database".
	// With "database" the events are shown in the admin, organization, repository
	// and user settings.
	RecordOutput AuditRecordOutput `ini:"RECORD_OUTPUT"`

	// Days to keep recorded events, 0 keeps them forever. Pruning is done by the
	// "cron.delete_old_audit_events" task.
	RetentionDays int64 `ini:"RETENTION_DAYS"`
}{
	RecordOutput:  AuditRecordOutputDisabled,
	RetentionDays: 30,
}

var defaultAudit = Audit

func loadAuditFrom(rootCfg ConfigProvider) {
	Audit = defaultAudit
	mustMapSetting(rootCfg, "audit", &Audit)

	Audit.RecordOutput = AuditRecordOutput(strings.ToLower(strings.TrimSpace(string(Audit.RecordOutput))))
	switch Audit.RecordOutput {
	case "":
		Audit.RecordOutput = AuditRecordOutputDisabled
	case AuditRecordOutputDisabled, AuditRecordOutputDatabase:
	default:
		LogStartupProblem(1, log.ERROR, "Invalid [audit].RECORD_OUTPUT %q, audit records are disabled", Audit.RecordOutput)
		Audit.RecordOutput = AuditRecordOutputDisabled
	}

	if Audit.RetentionDays < 0 {
		Audit.RetentionDays = 0 // keep forever
	}
}

// AuditRetentionPeriod is the age at which recorded events are pruned, zero meaning they are kept forever.
func AuditRetentionPeriod() time.Duration {
	return time.Duration(Audit.RetentionDays) * 24 * time.Hour
}

// AuditRecordEnabled reports whether audit events are recorded at all.
func AuditRecordEnabled() bool {
	return Audit.RecordOutput != AuditRecordOutputDisabled
}
