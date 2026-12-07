// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"

	"xorm.io/xorm"
)

func AddMergeQueueStackLanding(_ context.Context, x base.EngineMigration) error {
	type PullMergeQueueEntry struct {
		StackOperationID int64 `xorm:"NOT NULL DEFAULT 0 INDEX"`
	}
	type PullMergeQueueMember struct {
		ID           int64  `xorm:"pk autoincr"`
		EntryID      int64  `xorm:"INDEX NOT NULL"`
		PullID       int64  `xorm:"UNIQUE NOT NULL"`
		Position     int    `xorm:"NOT NULL"`
		HeadSHA      string `xorm:"VARCHAR(64) NOT NULL"`
		ParentSHA    string `xorm:"VARCHAR(64)"`
		BaseSHA      string `xorm:"VARCHAR(64)"`
		CandidateSHA string `xorm:"VARCHAR(64)"`
	}
	if _, err := x.SyncWithOptions(xorm.SyncOptions{IgnoreDropIndices: true, IgnoreConstrains: true}, new(PullMergeQueueEntry)); err != nil {
		return err
	}
	return x.Sync(new(PullMergeQueueMember))
}
