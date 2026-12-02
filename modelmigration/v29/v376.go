// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"

	"xorm.io/xorm"
)

func AddCompositePathToActionTaskStep(_ context.Context, x base.EngineMigration) error {
	type ActionTaskStep struct {
		CompositePath string `xorm:"VARCHAR(255) NOT NULL DEFAULT ''"`
	}

	_, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreConstrains:  true,
		IgnoreDropIndices: true,
	}, new(ActionTaskStep))
	return err
}
