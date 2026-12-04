// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"

	"xorm.io/xorm"
)

// AddCommitStatusRepoUpdatedIndex lets the recent status check contexts of a repository be found without scanning all its commit statuses.
func AddCommitStatusRepoUpdatedIndex(_ context.Context, x base.EngineMigration) error {
	type CommitStatus struct {
		RepoID      int64 `xorm:"INDEX(repo_updated)"`
		UpdatedUnix int64 `xorm:"INDEX(repo_updated)"`
	}

	_, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreDropIndices: true,
		IgnoreConstrains:  true,
	}, new(CommitStatus))
	return err
}
