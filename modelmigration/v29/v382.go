// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/json"
	"gitea.dev/modules/util"

	"xorm.io/xorm"
)

type protectedTagV382 struct {
	ID     int64  `xorm:"pk autoincr"`
	Config string `xorm:"LONGTEXT"`
}

func (protectedTagV382) TableName() string { return "protected_tag" }

// SplitTagProtectionDeletePermission copies the existing allowlists to the new delete allowlists,
// so that the users who could create or delete protected tags before can still do both.
func SplitTagProtectionDeletePermission(ctx context.Context, x base.EngineMigration) error {
	if _, err := x.SyncWithOptions(xorm.SyncOptions{IgnoreDropIndices: true}, new(protectedTagV382)); err != nil {
		return err
	}
	return base.EngineTransaction(x, func(sess base.Session) error {
		return base.IterateTableByColumn(ctx, x, sess, "id", nil, func(ctx context.Context, pt *protectedTagV382) error {
			config := map[string]any{}
			if pt.Config != "" {
				if err := json.Unmarshal([]byte(pt.Config), &config); err != nil {
					return err
				}
			}
			changed := false
			for from, to := range map[string]string{
				"allowlist_user_ids": "delete_allowlist_user_ids",
				"allowlist_team_ids": "delete_allowlist_team_ids",
			} {
				if v, ok := config[from]; ok {
					if _, done := config[to]; !done { // keep a retry idempotent
						config[to] = v
						changed = true
					}
				}
			}
			if !changed {
				return nil
			}
			configJSON, err := json.Marshal(config)
			util.MustNoError(err)
			_, err = sess.ID(pt.ID).Cols("config").Update(&protectedTagV382{Config: string(configJSON)})
			return err
		})
	})
}
