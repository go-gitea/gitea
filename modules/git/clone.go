// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"context"

	"gitea.dev/modules/git/gitrepo"
)

// CloneExternalRepo clones an external repository to the managed repository.
func CloneExternalRepo(ctx context.Context, fromRemoteURL string, toRepo RepositoryFacade, opts CloneRepoOptions) error {
	return Clone(ctx, fromRemoteURL, gitrepo.RepoLocalPath(toRepo), opts)
}

// CloneRepoToLocal clones into toLocalPath. For a regular checkout, pass the working
// tree root, not its .git directory. For a bare or mirror clone, pass the Git directory.
func CloneRepoToLocal(ctx context.Context, fromRepo RepositoryFacade, toLocalPath string, opts CloneRepoOptions) error {
	return Clone(ctx, gitrepo.RepoLocalPath(fromRepo), toLocalPath, opts)
}

func CloneManaged(ctx context.Context, fromRepo, toRepo RepositoryFacade, opts CloneRepoOptions) error {
	return Clone(ctx, gitrepo.RepoLocalPath(fromRepo), gitrepo.RepoLocalPath(toRepo), opts)
}
