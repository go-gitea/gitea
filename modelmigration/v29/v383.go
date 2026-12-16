// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"

	"xorm.io/xorm"
)

type teamGroupV383 struct {
	ID      int64 `xorm:"pk autoincr"`
	OrgID   int64 `xorm:"INDEX NOT NULL"`
	TeamID  int64 `xorm:"UNIQUE(s) NOT NULL"`
	GroupID int64 `xorm:"UNIQUE(s) INDEX NOT NULL"`
}

func (teamGroupV383) TableName() string { return "team_group" }

func AddTeamGroupScope(_ context.Context, x base.EngineMigration) error {
	type Team struct {
		IsGroupScoped bool `xorm:"NOT NULL DEFAULT false"`
	}
	if _, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreConstrains:  true,
		IgnoreDropIndices: true,
	}, new(Team)); err != nil {
		return err
	}
	return x.Sync(new(teamGroupV383)) // IgnoreConstrains above would skip the unique index
}
