// Copyright 2027 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"context"
	"time"

	"gitea.dev/models/db"
	"gitea.dev/modules/timeutil"

	"xorm.io/builder"
)

const maintenanceRetryPeriod = 24 * time.Hour

// RepoMaintenance is the state of the last "git gc" or "git repack" of a repository.
type RepoMaintenance struct { //revive:disable-line:exported
	RepoID       int64              `xorm:"pk"`
	IsWiki       bool               `xorm:"pk"`
	StartedUnix  timeutil.TimeStamp `xorm:"NOT NULL"`
	FinishedUnix timeutil.TimeStamp `xorm:"NOT NULL DEFAULT 0"` // stays 0 if Gitea was killed while it ran
	LastError    string             `xorm:"TEXT"`
}

func init() {
	db.RegisterModel(new(RepoMaintenance))
}

func maintenanceCond(repoID int64, isWiki bool) builder.Cond {
	return builder.Eq{"repo_id": repoID, "is_wiki": isWiki}
}

// StartMaintenance returns false if the last run recently failed or was interrupted, unless forced.
func StartMaintenance(ctx context.Context, repoID int64, isWiki, force bool) (bool, error) {
	last, has, err := db.Get[RepoMaintenance](ctx, maintenanceCond(repoID, isWiki))
	if err != nil {
		return false, err
	}
	now := timeutil.TimeStampNow()
	started := &RepoMaintenance{RepoID: repoID, IsWiki: isWiki, StartedUnix: now}
	if !has {
		return true, db.Insert(ctx, started)
	}
	succeeded := last.FinishedUnix != 0 && last.LastError == ""
	if !force && !succeeded && max(last.StartedUnix, last.FinishedUnix).AddDuration(maintenanceRetryPeriod) > now {
		return false, nil
	}
	_, err = db.GetEngine(ctx).Where(maintenanceCond(repoID, isWiki)).Cols("started_unix", "finished_unix", "last_error").Update(started)
	return true, err
}

func FinishMaintenance(ctx context.Context, repoID int64, isWiki bool, maintenanceErr error) error {
	finished := &RepoMaintenance{FinishedUnix: timeutil.TimeStampNow()}
	if maintenanceErr != nil {
		finished.LastError = maintenanceErr.Error()
	}
	_, err := db.GetEngine(ctx).Where(maintenanceCond(repoID, isWiki)).Cols("finished_unix", "last_error").Update(finished)
	return err
}
