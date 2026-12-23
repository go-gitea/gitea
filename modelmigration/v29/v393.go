// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
	modules_base "gitea.dev/modules/base"

	"xorm.io/builder"
	"xorm.io/xorm/schemas"
)

type sessionV392 struct {
	Key            string `xorm:"pk CHAR(16)"`
	Data           []byte `xorm:"BLOB"`
	LastAccessTime int64  `xorm:"expiry"`
}

func (sessionV392) TableName() string { return "session" }

// HashSessionIDs stores the sha256 of the session ID instead of the plaintext ID
func HashSessionIDs(ctx context.Context, x base.EngineMigration) error {
	sess := x.NewSession()
	defer sess.Close()

	// read the keys before widening the column: PostgreSQL blank-pads char(n) values,
	// so keys read afterwards would hash with padding spaces included
	var sessions []sessionV392
	if err := sess.Find(&sessions); err != nil {
		return err
	}

	// widen the key column so it can hold the 64-character hash; SQLite does not enforce the length
	if x.Dialect().URI().DBType != schemas.SQLITE {
		if err := base.ModifyColumn(ctx, x, "session", &schemas.Column{
			Name: "key",
			SQLType: schemas.SQLType{
				Name: "CHAR",
			},
			Length:         64,
			DefaultIsEmpty: true,
		}); err != nil {
			return err
		}
	}

	for _, s := range sessions {
		if _, err := sess.Table("session").Where(builder.Eq{"`key`": s.Key}).
			Update(map[string]any{"key": modules_base.EncodeSha256(s.Key)}); err != nil {
			return err
		}
	}
	return nil
}
