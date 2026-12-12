// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"context"

	"gitea.dev/modules/cache"
)

func GetCommitsCountCache(ctx context.Context, repo RepositoryFacade, commit *Commit) (int64, error) {
	if commit == nil {
		return 0, nil
	}
	return cache.GetInt64(cache.SafeCacheKey("git-commits-count:"+repo.GitRepoManagedID(), commit.ID.String()), func() (int64, error) {
		return CommitsCountOfCommit(ctx, repo, commit.ID.String())
	})
}
