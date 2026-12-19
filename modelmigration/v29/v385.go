// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"

	"xorm.io/xorm"
)

func AddUsageToPublicKey(_ context.Context, x base.EngineMigration) error {
	type PublicKey struct {
		Usage int `xorm:"NOT NULL DEFAULT 3"`
	}
	_, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreConstrains:  true,
		IgnoreDropIndices: true,
	}, new(PublicKey))
	return err
}
