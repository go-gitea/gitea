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

// PushFromLocal pushes from a local path to a managed repository.
func PushFromLocal(ctx context.Context, fromLocalPath string, toRepo RepositoryFacade, opts PushOptions) error {
	opts.Remote = gitrepo.RepoLocalPath(toRepo)
	return Push(ctx, gitrepo.RepositoryUnmanaged(fromLocalPath), opts)
}

// PushRefSpecFromCommit returns the refspec that pushes a commit to dstRef, a bare commit ID would push a same-named branch or tag instead.
func PushRefSpecFromCommit(commitID, dstRef string) string {
	return commitID + "^{commit}:" + dstRef
}
