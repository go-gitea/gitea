// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"
	"strings"

	"gitea.dev/modelmigration/base"

	"github.com/ProtonMail/go-crypto/openpgp"
)

type gpgKeyImportV382 struct {
	KeyID   string `xorm:"pk CHAR(16) NOT NULL"`
	Content string `xorm:"MEDIUMTEXT NOT NULL"`
}

func (gpgKeyImportV382) TableName() string { return "gpg_key_import" }

type gpgKeyV382 struct {
	ID           int64  `xorm:"pk autoincr"`
	KeyID        string `xorm:"INDEX CHAR(16) NOT NULL"`
	PrimaryKeyID string `xorm:"CHAR(16)"`
	CanSign      bool
}

func (gpgKeyV382) TableName() string { return "gpg_key" }

func DisableSigningForUnflaggedGPGSubkeys(ctx context.Context, x base.EngineMigration) error {
	return base.EngineTransaction(x, func(sess base.Session) error {
		return base.IterateTableByColumn(ctx, x, sess, "", nil, func(ctx context.Context, keyImport *gpgKeyImportV382) error {
			entities, _ := openpgp.ReadArmoredKeyRing(strings.NewReader(keyImport.Content))
			for _, entity := range entities {
				if entity.PrimaryKey.KeyIdString() != keyImport.KeyID {
					continue
				}
				for _, subkey := range entity.Subkeys {
					if subkey.Sig.FlagSign {
						continue
					}
					if _, err := sess.Where("key_id=? AND primary_key_id=?", subkey.PublicKey.KeyIdString(), keyImport.KeyID).Cols("can_sign").Update(&gpgKeyV382{}); err != nil {
						return err
					}
				}
			}
			return nil
		})
	})
}
