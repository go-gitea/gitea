// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"
	"errors"
	"io/fs"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/git"
)

// Stale export markers would keep repositories accessible after they become private.
func RemoveGitDaemonExportOK(ctx context.Context, x base.EngineMigration) error {
	type Repository struct {
		ID        int64
		OwnerName string
		Name      string
	}
	sess := x.NewSession()
	defer sess.Close()
	return base.IterateTableByColumn(ctx, x, sess, "id", nil, func(ctx context.Context, repo *Repository) error {
		err := git.RemoveRepoFileOrDir(ctx, base.LocalCodeGitRepo(repo.OwnerName, repo.Name), "git-daemon-export-ok")
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
}
