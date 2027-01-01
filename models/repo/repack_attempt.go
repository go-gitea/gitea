// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"context"
	"time"

	"gitea.dev/models/db"
	"gitea.dev/modules/timeutil"

	"xorm.io/builder"
)

const repackRetryPeriod = 24 * time.Hour

// RepoRepackAttempt only exists while a geometric repack is running or after it failed.
type RepoRepackAttempt struct { //revive:disable-line:exported
	RepoID      int64              `xorm:"pk"`
	IsWiki      bool               `xorm:"pk"`
	CreatedUnix timeutil.TimeStamp `xorm:"created NOT NULL"`
}

func init() {
	db.RegisterModel(new(RepoRepackAttempt))
}

// StartRepackAttempt returns false if a recent attempt did not succeed.
func StartRepackAttempt(ctx context.Context, repoID int64, isWiki bool) (bool, error) {
	recent, err := db.Exist[RepoRepackAttempt](ctx, builder.Eq{"repo_id": repoID, "is_wiki": isWiki}.
		And(builder.Gt{"created_unix": timeutil.TimeStampNow().AddDuration(-repackRetryPeriod)}))
	if err != nil || recent {
		return false, err
	}
	if err := DeleteRepackAttempt(ctx, repoID, isWiki); err != nil {
		return false, err
	}
	return true, db.Insert(ctx, &RepoRepackAttempt{RepoID: repoID, IsWiki: isWiki})
}

func DeleteRepackAttempt(ctx context.Context, repoID int64, isWiki bool) error {
	_, err := db.GetEngine(ctx).Where(builder.Eq{"repo_id": repoID, "is_wiki": isWiki}).Delete(new(RepoRepackAttempt))
	return err
}
