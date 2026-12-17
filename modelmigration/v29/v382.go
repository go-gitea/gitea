// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/timeutil"

	"xorm.io/xorm"
)

func AddPullArtifactTables(_ context.Context, x base.EngineMigration) error {
	type PullArtifact struct {
		ID            int64              `xorm:"pk autoincr"`
		RepoID        int64              `xorm:"INDEX NOT NULL"`
		IssueID       int64              `xorm:"UNIQUE(number) UNIQUE(name) NOT NULL"`
		Number        int64              `xorm:"UNIQUE(number) NOT NULL"`
		CreatorID     int64              `xorm:"UNIQUE(name) NOT NULL"`
		Name          string             `xorm:"VARCHAR(255) NOT NULL"`
		LowerName     string             `xorm:"UNIQUE(name) VARCHAR(255) NOT NULL"`
		Type          string             `xorm:"VARCHAR(20) NOT NULL"`
		UpdaterID     int64              `xorm:"NOT NULL DEFAULT 0"`
		LatestVersion int64              `xorm:"NOT NULL DEFAULT 0"`
		CreatedUnix   timeutil.TimeStamp `xorm:"created"`
		UpdatedUnix   timeutil.TimeStamp `xorm:"updated"`
	}
	type PullArtifactVersion struct {
		ID          int64              `xorm:"pk autoincr"`
		ArtifactID  int64              `xorm:"UNIQUE(version) NOT NULL"`
		Version     int64              `xorm:"UNIQUE(version) NOT NULL"`
		Body        string             `xorm:"LONGTEXT"`
		CommitOID   string             `xorm:"VARCHAR(64) NOT NULL DEFAULT ''"`
		ActorID     int64              `xorm:"NOT NULL DEFAULT 0"`
		CreatedUnix timeutil.TimeStamp `xorm:"created"`
	}
	type PullArtifactIndex struct {
		GroupID  int64 `xorm:"pk"`
		MaxIndex int64 `xorm:"index"`
	}
	if err := x.Sync(new(PullArtifact), new(PullArtifactVersion), new(PullArtifactIndex)); err != nil {
		return err
	}

	type Attachment struct {
		PullArtifactID int64 `xorm:"INDEX NOT NULL DEFAULT 0"`
	}
	_, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreConstrains:  true,
		IgnoreDropIndices: true,
	}, new(Attachment))
	return err
}
