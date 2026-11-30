// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/timeutil"
)

type securityReport376 struct {
	ID            int64              `xorm:"pk autoincr"`
	UUID          string             `xorm:"VARCHAR(36) UNIQUE NOT NULL"`
	RepoID        int64              `xorm:"UNIQUE(repo_index) NOT NULL"`
	Index         int64              `xorm:"UNIQUE(repo_index) NOT NULL"`
	ReporterID    int64              `xorm:"INDEX NOT NULL"`
	Title         string             `xorm:"VARCHAR(255) NOT NULL"`
	Content       string             `xorm:"LONGTEXT"`
	Severity      int                `xorm:"NOT NULL DEFAULT 0"`
	State         int                `xorm:"INDEX NOT NULL"`
	DuplicateOfID int64              `xorm:"INDEX NOT NULL DEFAULT 0"`
	CloserID      int64              `xorm:"NOT NULL DEFAULT 0"`
	AdvisoryURL   string             `xorm:"VARCHAR(1024)"`
	DisclosedUnix timeutil.TimeStamp `xorm:"INDEX NOT NULL DEFAULT 0"`
	ClosedUnix    timeutil.TimeStamp `xorm:"NOT NULL DEFAULT 0"`
	CreatedUnix   timeutil.TimeStamp `xorm:"INDEX created"`
	UpdatedUnix   timeutil.TimeStamp `xorm:"updated"`
}

func (securityReport376) TableName() string {
	return "security_report"
}

type securityReportIndex376 struct {
	GroupID  int64 `xorm:"pk"`
	MaxIndex int64 `xorm:"index"`
}

func (securityReportIndex376) TableName() string {
	return "security_report_index"
}

type securityReportActivity376 struct {
	ID          int64              `xorm:"pk autoincr"`
	ReportID    int64              `xorm:"INDEX NOT NULL"`
	PosterID    int64              `xorm:"NOT NULL"`
	Type        int                `xorm:"NOT NULL"`
	IsInternal  bool               `xorm:"NOT NULL DEFAULT false"`
	Content     string             `xorm:"LONGTEXT"`
	OldValue    string             `xorm:"VARCHAR(1024)"`
	NewValue    string             `xorm:"VARCHAR(1024)"`
	RefID       int64              `xorm:"NOT NULL DEFAULT 0"`
	CreatedUnix timeutil.TimeStamp `xorm:"INDEX created"`
}

func (securityReportActivity376) TableName() string {
	return "security_report_activity"
}

type securityReportGuest376 struct {
	ID          int64              `xorm:"pk autoincr"`
	ReportID    int64              `xorm:"UNIQUE(s) NOT NULL"`
	UserID      int64              `xorm:"UNIQUE(s) INDEX NOT NULL"`
	DoerID      int64              `xorm:"NOT NULL"`
	CreatedUnix timeutil.TimeStamp `xorm:"created"`
}

func (securityReportGuest376) TableName() string {
	return "security_report_guest"
}

type securityReportLabel376 struct {
	ID       int64 `xorm:"pk autoincr"`
	ReportID int64 `xorm:"UNIQUE(s) NOT NULL"`
	LabelID  int64 `xorm:"UNIQUE(s) INDEX NOT NULL"`
}

func (securityReportLabel376) TableName() string {
	return "security_report_label"
}

func AddSecurityReportTables(_ context.Context, x base.EngineMigration) error {
	return x.Sync(new(securityReport376), new(securityReportIndex376), new(securityReportActivity376), new(securityReportGuest376), new(securityReportLabel376))
}
