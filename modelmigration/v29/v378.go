// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/json"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/xorm"
)

type protectedTagConfigV378 struct {
	AllowlistUserIDs []int64 `xorm:"JSON TEXT" json:"allowlist_user_ids,omitzero"`
	AllowlistTeamIDs []int64 `xorm:"JSON TEXT" json:"allowlist_team_ids,omitzero"`
}

type protectedTagV378 struct {
	ID          int64 `xorm:"pk autoincr"`
	RepoID      int64
	NamePattern string
	Config      string `xorm:"LONGTEXT"`
	CreatedUnix timeutil.TimeStamp
	UpdatedUnix timeutil.TimeStamp
}

func (protectedTagV378) TableName() string { return "protected_tag" }

type intermediateProtectedTag struct {
	ID        int64                  `xorm:"pk autoincr"`
	NewConfig string                 `xorm:"LONGTEXT config"`
	OldConfig protectedTagConfigV378 `xorm:"extends"`
}

func (intermediateProtectedTag) TableName() string { return "protected_tag" }

func MoveTagProtectionConfigToJSON(ctx context.Context, x base.EngineMigration) error {
	if _, err := x.SyncWithOptions(xorm.SyncOptions{IgnoreDropIndices: true}, new(protectedTagV378)); err != nil {
		return err
	}
	exists, err := x.Dialect().IsColumnExist(x.DB(), ctx, "protected_tag", "allowlist_user_i_ds")
	if err != nil || !exists {
		return err
	}

	return base.EngineTransaction(x, func(sess base.Session) error {
		err := base.IterateTableByColumn(ctx, x, sess, "id", nil, func(ctx context.Context, pt *intermediateProtectedTag) error {
			if pt.NewConfig != "" {
				return nil // skip the already migrated rows
			}
			configJSON, err := json.Marshal(pt.OldConfig)
			util.MustNoError(err)
			_, err = sess.ID(pt.ID).Cols("config").Update(&protectedTagV378{Config: string(configJSON)})
			return err
		})
		if err != nil {
			return err
		}
		legacyTableInfo, err := x.TableInfo(new(protectedTagConfigV378))
		if err != nil {
			return err
		}
		return base.DropTableColumns(sess, "protected_tag", legacyTableInfo.ColumnsSeq()...)
	})
}
