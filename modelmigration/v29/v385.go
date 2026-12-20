// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"

	"xorm.io/xorm"
)

func AddDeleteBranchAfterMergeToPullMergeQueueEntry(_ context.Context, x base.EngineMigration) error {
	type PullMergeQueueEntry struct {
		DeleteBranchAfterMerge bool `xorm:"NOT NULL DEFAULT false"`
	}
	_, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreConstrains:  true,
		IgnoreDropIndices: true,
	}, new(PullMergeQueueEntry))
	return err
}
