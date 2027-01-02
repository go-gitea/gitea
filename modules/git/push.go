// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"context"

	"gitea.dev/modules/git/gitrepo"
)

// PushManaged pushes from one managed repository to another managed repository.
func PushManaged(ctx context.Context, fromRepo, toRepo RepositoryFacade, opts PushOptions) error {
	opts.Remote = gitrepo.RepoLocalPath(toRepo)
	return Push(ctx, fromRepo, opts)
}

// PushFromLocal pushes from a local Git directory to a managed repository.
// As with gitrepo.RepositoryUnmanaged, relative paths are resolved against setting.RepoRootPath.
func PushFromLocal(ctx context.Context, fromLocalPath string, toRepo RepositoryFacade, opts PushOptions) error {
	opts.Remote = gitrepo.RepoLocalPath(toRepo)
	return Push(ctx, gitrepo.RepositoryUnmanaged(fromLocalPath), opts)
}
