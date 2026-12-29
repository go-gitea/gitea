// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"context"
	"slices"

	"gitea.dev/models/db"
	"gitea.dev/modules/timeutil"
)

// CommitContribution is a user's commit reachable from the default branch.
type CommitContribution struct {
	ID         int64              `xorm:"pk autoincr"`
	RepoID     int64              `xorm:"UNIQUE(repo_commit) NOT NULL"`
	CommitID   string             `xorm:"VARCHAR(64) UNIQUE(repo_commit) NOT NULL"`
	UserID     int64              `xorm:"INDEX(user_date) NOT NULL"`
	AuthorUnix timeutil.TimeStamp `xorm:"INDEX(user_date) NOT NULL"`
}

func init() {
	db.RegisterModel(new(CommitContribution))
}

func UpdateCommitContributions(ctx context.Context, repo *Repository, head string, rebuild bool, commits []CommitContribution) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		if rebuild {
			if _, err := db.GetEngine(ctx).Delete(&CommitContribution{RepoID: repo.ID}); err != nil {
				return err
			}
		}
		for batch := range slices.Chunk(commits, db.MaxBatchInsertSize(new(CommitContribution))) {
			if err := db.Insert(ctx, batch); err != nil {
				return err
			}
		}
		return UpdateIndexerStatus(ctx, repo, RepoIndexerTypeCommits, head)
	})
}
