// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/timeutil"

	"xorm.io/xorm"
)

type orgGroupV382 struct {
	ID          int64              `xorm:"pk autoincr"`
	OwnerID     int64              `xorm:"UNIQUE(s) INDEX NOT NULL"`
	ParentID    int64              `xorm:"UNIQUE(s) NOT NULL DEFAULT 0"`
	LowerName   string             `xorm:"UNIQUE(s) NOT NULL"`
	Name        string             `xorm:"NOT NULL"`
	Description string             `xorm:"TEXT"`
	Visibility  int                `xorm:"NOT NULL DEFAULT 0"`
	CreatedUnix timeutil.TimeStamp `xorm:"INDEX created"`
	UpdatedUnix timeutil.TimeStamp `xorm:"INDEX updated"`
}

func (orgGroupV382) TableName() string { return "org_group" }

type orgGroupRedirectV382 struct {
	ID        int64  `xorm:"pk autoincr"`
	OwnerID   int64  `xorm:"UNIQUE(s) NOT NULL"`
	ParentID  int64  `xorm:"UNIQUE(s) NOT NULL DEFAULT 0"`
	LowerName string `xorm:"UNIQUE(s) NOT NULL"`
	GroupID   int64  `xorm:"INDEX NOT NULL"`
}

func (orgGroupRedirectV382) TableName() string { return "org_group_redirect" }

func AddOrgGroups(_ context.Context, x base.EngineMigration) error {
	type Repository struct {
		GroupID   int64  `xorm:"INDEX NOT NULL DEFAULT 0"`
		GroupPath string `xorm:"TEXT"`
	}
	if _, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreConstrains:  true,
		IgnoreDropIndices: true,
	}, new(Repository)); err != nil {
		return err
	}
	return x.Sync(new(orgGroupV382), new(orgGroupRedirectV382)) // IgnoreConstrains above would skip the unique indexes
}
