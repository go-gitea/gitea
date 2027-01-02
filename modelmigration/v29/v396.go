// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/timeutil"

	"xorm.io/xorm"
)

func AddReviewViewedFile(_ context.Context, x base.EngineMigration) error {
	type ReviewViewedFile struct {
		ID          int64              `xorm:"pk autoincr"`
		UserID      int64              `xorm:"NOT NULL UNIQUE(user_pull_diff)"`
		PullID      int64              `xorm:"NOT NULL INDEX UNIQUE(user_pull_diff)"`
		DiffHash    string             `xorm:"VARCHAR(64) NOT NULL UNIQUE(user_pull_diff)"`
		Path        string             `xorm:"TEXT NOT NULL"`
		UpdatedUnix timeutil.TimeStamp `xorm:"updated"`
	}
	type ReviewState struct {
		Migrated bool `xorm:"NOT NULL DEFAULT false"`
	}
	_, err := x.SyncWithOptions(xorm.SyncOptions{IgnoreDropIndices: true, IgnoreConstrains: true}, new(ReviewState))
	if err != nil {
		return err
	}
	return x.Sync(new(ReviewViewedFile))
}
