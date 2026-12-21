// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"
	"strings"

	"gitea.dev/modelmigration/base"

	"xorm.io/builder"
	"xorm.io/xorm"
)

func AddStoragePathToRepository(ctx context.Context, x base.EngineMigration) error {
	syncOpts := xorm.SyncOptions{IgnoreDropIndices: true, IgnoreConstrains: true}
	if err := addStoragePathColumn(x, syncOpts); err != nil {
		return err
	}
	if err := backfillStoragePath(ctx, x); err != nil {
		return err
	}
	// add the unique index after backfilling, otherwise the empty defaults conflict
	return addStoragePathIndex(x, syncOpts)
}

func addStoragePathColumn(x base.EngineMigration, syncOpts xorm.SyncOptions) error {
	type Repository struct {
		StoragePath string `xorm:"VARCHAR(255) NOT NULL DEFAULT ''"`
	}
	_, err := x.SyncWithOptions(syncOpts, new(Repository))
	return err
}

func addStoragePathIndex(x base.EngineMigration, syncOpts xorm.SyncOptions) error {
	type Repository struct {
		StoragePath string `xorm:"VARCHAR(255) UNIQUE NOT NULL DEFAULT ''"`
	}
	_, err := x.SyncWithOptions(syncOpts, new(Repository))
	return err
}

func backfillStoragePath(ctx context.Context, x base.EngineMigration) error {
	type Repository struct {
		ID          int64
		OwnerName   string
		LowerName   string
		StoragePath string
	}
	// autocommit (no outer transaction), so a huge table doesn't produce a huge transaction
	sess := x.NewSession()
	defer sess.Close()
	return base.IterateTableByColumn(ctx, x, sess, "id", builder.Eq{"storage_path": ""}, func(_ context.Context, repo *Repository) error {
		// the legacy layout: "<lower owner name>/<lower repo name>", without the ".git" suffix
		path := strings.ToLower(repo.OwnerName) + "/" + repo.LowerName
		_, err := sess.ID(repo.ID).Cols("storage_path").Update(&Repository{StoragePath: path})
		return err
	})
}
