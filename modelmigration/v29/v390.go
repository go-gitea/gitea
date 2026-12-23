// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
	base_module "gitea.dev/modules/base"

	"xorm.io/xorm"
)

func AddTokenHashToActionRunnerToken(ctx context.Context, x base.EngineMigration) error {
	type ActionRunnerToken struct {
		ID        int64 `xorm:"pk autoincr"`
		Token     string
		TokenHash string `xorm:"VARCHAR(64) INDEX NOT NULL DEFAULT ''"`
	}
	if _, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreConstrains:  true,
		IgnoreDropIndices: true,
	}, new(ActionRunnerToken)); err != nil {
		return err
	}
	return base.EngineTransaction(x, func(sess base.Session) error {
		return base.IterateTableByColumn(ctx, x, sess, "id", nil, func(ctx context.Context, token *ActionRunnerToken) error {
			_, err := sess.ID(token.ID).Cols("token_hash").Update(&ActionRunnerToken{TokenHash: base_module.EncodeSha256(token.Token)})
			return err
		})
	})
}
