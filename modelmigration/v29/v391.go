// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
	base_module "gitea.dev/modules/base"

	"xorm.io/xorm"
)

func HashTeamInviteToken(ctx context.Context, x base.EngineMigration) error {
	exist, err := x.Dialect().IsColumnExist(x.DB(), ctx, "team_invite", "token")
	if err != nil || !exist {
		return err
	}

	type TeamInvite struct {
		ID        int64 `xorm:"pk autoincr"`
		Token     string
		TokenHash string `xorm:"VARCHAR(64) NOT NULL DEFAULT ''"`
	}
	if _, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreConstrains:  true,
		IgnoreDropIndices: true,
	}, new(TeamInvite)); err != nil {
		return err
	}
	return base.EngineTransaction(x, func(sess base.Session) error {
		if err := base.IterateTableByColumn(ctx, x, sess, "id", nil, func(ctx context.Context, invite *TeamInvite) error {
			_, err := sess.ID(invite.ID).Cols("token_hash").Update(&TeamInvite{TokenHash: base_module.EncodeSha256(invite.Token)})
			return err
		}); err != nil {
			return err
		}
		return base.DropTableColumns(sess, "team_invite", "token")
	})
}
