// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"

	"xorm.io/xorm"
)

func AddStateReasonToIssue(_ context.Context, x base.EngineMigration) error {
	type Issue struct {
		StateReason      string `xorm:"VARCHAR(20) NOT NULL DEFAULT ''"`
		DuplicateIssueID int64  `xorm:"NOT NULL DEFAULT 0"`
	}
	_, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreConstrains:  true,
		IgnoreDropIndices: true,
	}, new(Issue))
	return err
}
