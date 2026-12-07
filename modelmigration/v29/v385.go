// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/timeutil"
)

func AddMergeQueueLandingTable(_ context.Context, x base.EngineMigration) error {
	type PullMergeQueueLanding struct {
		ID            int64              `xorm:"pk autoincr"`
		RepoID        int64              `xorm:"UNIQUE(branch) NOT NULL"`
		BaseBranch    string             `xorm:"UNIQUE(branch) VARCHAR(255) NOT NULL"`
		EntryIDs      []int64            `xorm:"TEXT JSON NOT NULL"`
		TargetBaseSHA string             `xorm:"VARCHAR(64) NOT NULL"`
		CandidateSHA  string             `xorm:"VARCHAR(64)"`
		MergeMethod   string             `xorm:"VARCHAR(20)"`
		Builds        string             `xorm:"LONGTEXT"`
		Outcome       string             `xorm:"VARCHAR(20) NOT NULL DEFAULT ''"`
		Attempt       int                `xorm:"NOT NULL DEFAULT 0"`
		RunID         int64              `xorm:"NOT NULL DEFAULT 0"`
		RunAttemptID  int64              `xorm:"NOT NULL DEFAULT 0"`
		Workflow      string             `xorm:"VARCHAR(255)"`
		DeadlineUnix  timeutil.TimeStamp `xorm:"NOT NULL DEFAULT 0"`
		LandingSHA    string             `xorm:"VARCHAR(64)"`
		Tags          string             `xorm:"TEXT"`
		FailureReason string             `xorm:"TEXT"`
		ResultDigest  string             `xorm:"VARCHAR(64)"`
		CreatedUnix   timeutil.TimeStamp `xorm:"created"`
	}
	return x.Sync(new(PullMergeQueueLanding))
}
