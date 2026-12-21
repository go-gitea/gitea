// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"

	"xorm.io/xorm"
)

func AddImmutableReleases(ctx context.Context, x base.EngineMigration) error {
	type Release struct {
		IsImmutable bool `xorm:"NOT NULL DEFAULT false"`
	}

	type ImmutableTag struct {
		RepoID  int64  `xorm:"pk"`
		TagName string `xorm:"pk"`
	}

	if _, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreConstrains:  true,
		IgnoreDropIndices: true,
	}, new(ImmutableTag), new(Release)); err != nil {
		return err
	}

	exist, err := x.Dialect().IsColumnExist(x.DB(), ctx, "release", "lower_tag_name")
	if err != nil || !exist {
		return err
	}
	return base.EngineTransaction(x, func(sess base.Session) error {
		return base.DropTableColumns(sess, "release", "lower_tag_name")
	})
}
