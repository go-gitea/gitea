// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
)

func AddRepositoryPin(_ context.Context, x base.EngineMigration) error {
	type RepositoryPin struct {
		ID       int64 `xorm:"pk autoincr"`
		OwnerID  int64 `xorm:"UNIQUE(s) NOT NULL"`
		RepoID   int64 `xorm:"UNIQUE(s) INDEX NOT NULL"`
		PinOrder int   `xorm:"NOT NULL DEFAULT 0"`
	}
	return x.Sync(new(RepositoryPin))
}
