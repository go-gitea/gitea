// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"context"

	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/reqctx"
)

// contextKey is a value for use with context.WithValue.
type contextKey struct {
	key string
}

// OpenRepositoryFromContext reuses a repository from the request context when available.
// The caller must call Close on the returned repository.
func OpenRepositoryFromContext(ctx context.Context, repo RepositoryFacade) (*Repository, error) {
	if reqCtx := reqctx.FromContext(ctx); reqCtx != nil {
		return RepositoryFromRequestContext(reqCtx, repo)
	}
	return OpenRepository(ctx, repo)
}

// RepositoryFromRequestContext returns the repository at the given relative path in the provided request context.
// Caller doesn't need to close the git repo manually (although it's also fine),
// the git repo will be automatically closed when the request context completes.
func RepositoryFromRequestContext(ctx reqctx.RequestContext, repo RepositoryFacade) (*Repository, error) {
	ck := contextKey{key: repo.GitRepoLocation()}
	if gitRepo, ok := ctx.Value(ck).(*Repository); ok {
		return gitRepo, nil
	}
	gitRepo, err := OpenRepository(ctx, repo)
	if err != nil {
		return nil, err
	}

	ctx.AddCleanUp(gitRepo.HijackClose())
	ctx.SetContextValue(ck, gitRepo)
	return gitRepo, nil
}

func UpdateServerInfo(ctx context.Context, repo RepositoryFacade) error {
	_, _, err := gitcmd.NewCommand("update-server-info").WithRepo(repo).RunStdBytes(ctx)
	return err
}
