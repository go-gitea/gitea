// Copyright 2027 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"

	"xorm.io/xorm"
)

func AddUniqueStopwatchIndex(_ context.Context, x base.EngineMigration) error {
	type Stopwatch struct {
		ID      int64 `xorm:"pk autoincr"`
		IssueID int64 `xorm:"UNIQUE(s)"`
		UserID  int64 `xorm:"INDEX UNIQUE(s)"`
	}

	// the oldest stopwatch covers the time of its duplicates, so nothing is lost by deleting them
	var duplicates []Stopwatch
	if err := x.Where("id NOT IN (SELECT MIN(id) FROM stopwatch GROUP BY issue_id, user_id)").Find(&duplicates); err != nil {
		return err
	}
	for _, sw := range duplicates {
		if _, err := x.ID(sw.ID).Delete(new(Stopwatch)); err != nil {
			return err
		}
	}

	_, err := x.SyncWithOptions(xorm.SyncOptions{IgnoreDropIndices: true}, new(Stopwatch))
	return err
}
