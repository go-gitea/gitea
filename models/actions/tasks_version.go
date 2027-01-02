// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"

	"gitea.dev/models/db"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
)

// ActionTasksVersion
// If both ownerID and repoID is zero, its scope is global.
// If ownerID is not zero and repoID is zero, its scope is org (there is no user-level runner currently).
// If ownerID is zero and repoID is not zero, its scope is repo.
type ActionTasksVersion struct {
	ID          int64 `xorm:"pk autoincr"`
	OwnerID     int64 `xorm:"UNIQUE(owner_repo)"`
	RepoID      int64 `xorm:"INDEX UNIQUE(owner_repo)"`
	Version     int64
	CreatedUnix timeutil.TimeStamp `xorm:"created"`
	UpdatedUnix timeutil.TimeStamp `xorm:"updated"`
}

func init() {
	db.RegisterModel(new(ActionTasksVersion))
}

func GetTasksVersionByScope(ctx context.Context, ownerID, repoID int64) (int64, error) {
	var tasksVersion ActionTasksVersion
	has, err := db.GetEngine(ctx).Where("owner_id = ? AND repo_id = ?", ownerID, repoID).Cols("version").Get(&tasksVersion)
	if err != nil {
		return 0, err
	} else if !has {
		return 0, nil
	}
	return tasksVersion.Version, err
}

// GetOrInitializeTasksVersionByScope initializes just the requested scope, not
// unrelated runners. The steady-state polling path remains a single read.
func GetOrInitializeTasksVersionByScope(ctx context.Context, ownerID, repoID int64) (int64, error) {
	version, err := GetTasksVersionByScope(ctx, ownerID, repoID)
	if err != nil || version != 0 {
		return version, err
	}
	if err := upsertTasksVersion(ctx, ownerID, repoID, false); err != nil {
		return 0, err
	}
	return GetTasksVersionByScope(ctx, ownerID, repoID)
}

// Upsert only on initialization or a missing-row bump. The unique scope key
// resolves races with another initial poll or a real scheduling notification.
func upsertTasksVersion(ctx context.Context, ownerID, repoID int64, bump bool) error {
	now := timeutil.TimeStampNow()
	e := db.GetEngine(ctx)
	switch {
	case setting.Database.Type.IsPostgreSQL() || setting.Database.Type.IsSQLite3():
		query := "INSERT INTO action_tasks_version (owner_id,repo_id,version,created_unix,updated_unix) VALUES (?,?,1,?,?) ON CONFLICT (owner_id,repo_id) DO UPDATE SET version=1 WHERE action_tasks_version.version=0"
		if bump {
			query = "INSERT INTO action_tasks_version (owner_id,repo_id,version,created_unix,updated_unix) VALUES (?,?,1,?,?) ON CONFLICT (owner_id,repo_id) DO UPDATE SET version=action_tasks_version.version+1"
		}
		_, err := e.Exec(query, ownerID, repoID, now, now)
		return err
	case setting.Database.Type.IsMySQL():
		query := "INSERT INTO action_tasks_version (owner_id,repo_id,version,created_unix,updated_unix) VALUES (?,?,1,?,?) ON DUPLICATE KEY UPDATE version=CASE WHEN version=0 THEN 1 ELSE version END"
		if bump {
			query = "INSERT INTO action_tasks_version (owner_id,repo_id,version,created_unix,updated_unix) VALUES (?,?,1,?,?) ON DUPLICATE KEY UPDATE version=version+1"
		}
		_, err := e.Exec(query, ownerID, repoID, now, now)
		return err
	case setting.Database.Type.IsMSSQL():
		matched := "WHEN MATCHED AND target.version=0 THEN UPDATE SET version=1"
		if bump {
			matched = "WHEN MATCHED THEN UPDATE SET version=target.version+1"
		}
		_, err := e.Exec(`MERGE INTO action_tasks_version WITH (HOLDLOCK) AS target
USING (SELECT ? AS owner_id, ? AS repo_id) AS source
ON target.owner_id=source.owner_id AND target.repo_id=source.repo_id
`+matched+`
WHEN NOT MATCHED THEN INSERT (owner_id,repo_id,version,created_unix,updated_unix) VALUES (source.owner_id,source.repo_id,1,?,?);`, ownerID, repoID, now, now)
		return err
	default:
		return util.ErrInvalidArgument
	}
}

func increaseTasksVersionByScope(ctx context.Context, ownerID, repoID int64) error {
	result, err := db.GetEngine(ctx).Exec("UPDATE action_tasks_version SET version = version + 1 WHERE owner_id = ? AND repo_id = ?", ownerID, repoID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}

	if affected == 0 {
		// Another request may initialize the scope after the UPDATE found no row.
		// Preserve this notification even in that case.
		return upsertTasksVersion(ctx, ownerID, repoID, true)
	}

	return nil
}

func IncreaseTaskVersion(ctx context.Context, ownerID, repoID int64) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		// 1. increase global
		if err := increaseTasksVersionByScope(ctx, 0, 0); err != nil {
			log.Error("IncreaseTasksVersionByScope(Global): %v", err)
			return err
		}

		// 2. increase owner
		if ownerID > 0 {
			if err := increaseTasksVersionByScope(ctx, ownerID, 0); err != nil {
				log.Error("IncreaseTasksVersionByScope(Owner): %v", err)
				return err
			}
		}

		// 3. increase repo
		if repoID > 0 {
			if err := increaseTasksVersionByScope(ctx, 0, repoID); err != nil {
				log.Error("IncreaseTasksVersionByScope(Repo): %v", err)
				return err
			}
		}

		return nil
	})
}
