// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
)

func AddCommitCommentTable(_ context.Context, x base.EngineMigration) error {
	type CommitComment struct {
		ID        int64  `xorm:"pk autoincr"`
		CommentID int64  `xorm:"UNIQUE NOT NULL"`
		RepoID    int64  `xorm:"INDEX(repo_commit) NOT NULL"`
		CommitSHA string `xorm:"VARCHAR(64) INDEX(repo_commit) NOT NULL"`
	}
	return x.Sync(new(CommitComment))
}
