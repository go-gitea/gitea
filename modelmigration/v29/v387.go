// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"
	"fmt"

	"gitea.dev/modelmigration/base"

	"xorm.io/builder"
	"xorm.io/xorm"
)

// ReplaceRepositoryIsMirrorWithRepoType adds repository.repo_type, fills it from repository.is_mirror
// and drops is_mirror only after the filled values have been verified.
func ReplaceRepositoryIsMirrorWithRepoType(ctx context.Context, x base.EngineMigration) error {
	const repoTypeMirror = 1 // keep in sync with repo_model.TypeMirror

	type Repository struct {
		RepoType int `xorm:"INDEX NOT NULL DEFAULT 0"`
	}
	if _, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreConstrains:  true,
		IgnoreDropIndices: true,
	}, new(Repository)); err != nil {
		return err
	}

	exists, err := x.Dialect().IsColumnExist(x.DB(), ctx, "repository", "is_mirror")
	if err != nil || !exists {
		return err
	}

	// step 1: fill repo_type and verify the result
	if err := base.EngineTransaction(x, func(sess base.Session) error {
		if _, err := sess.Table("repository").Where(builder.Eq{"is_mirror": true}).Update(map[string]any{"repo_type": repoTypeMirror}); err != nil {
			return err
		}
		wrongMirror, err := sess.Table("repository").Where(builder.Eq{"is_mirror": true}.And(builder.Neq{"repo_type": repoTypeMirror})).Count()
		if err != nil {
			return err
		}
		wrongNormal, err := sess.Table("repository").Where(builder.Eq{"is_mirror": false}.And(builder.Eq{"repo_type": repoTypeMirror})).Count()
		if err != nil {
			return err
		}
		if wrongMirror != 0 || wrongNormal != 0 {
			return fmt.Errorf("ReplaceRepositoryIsMirrorWithRepoType: repo_type does not match is_mirror (%d mirrors, %d non-mirrors)", wrongMirror, wrongNormal)
		}
		return nil
	}); err != nil {
		return err
	}

	// step 2: repo_type is in place, drop the old column
	return base.EngineTransaction(x, func(sess base.Session) error {
		return base.DropTableColumns(sess, "repository", "is_mirror")
	})
}
