// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package renderhelper

import (
	"context"
	"io"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/reqctx"
)

// maxCommitIDChecks is how many distinct hash-like words one request looks up in a repository, the rest are not linked.
// 200 covers a changelog of two default commit graph pages. It is a variable for tests.
var maxCommitIDChecks = 200

type commitChecker struct {
	ctx          context.Context
	commitCache  map[string]bool
	repoOptional *repo_model.Repository

	gitRepo       *git.Repository
	gitRepoCloser io.Closer
}

type commitCacheKey struct{ repoID int64 }

func newCommitChecker(ctx context.Context, repo *repo_model.Repository) *commitChecker {
	c := &commitChecker{ctx: ctx, commitCache: make(map[string]bool), repoOptional: repo}
	// a page renders its comments one after another, they share the lookups of the request
	if store := reqctx.GetRequestDataStore(ctx); store != nil && repo != nil {
		if shared, ok := store.GetContextValue(commitCacheKey{repo.ID}).(map[string]bool); ok {
			c.commitCache = shared
		} else {
			store.SetContextValue(commitCacheKey{repo.ID}, c.commitCache)
		}
	}
	return c
}

func (c *commitChecker) Close() error {
	if c.gitRepoCloser != nil {
		return c.gitRepoCloser.Close()
	}
	return nil
}

func (c *commitChecker) IsCommitIDExisting(commitID string) bool {
	if c.repoOptional == nil {
		return false
	}
	exist, inCache := c.commitCache[commitID]
	if inCache {
		return exist
	}
	if len(c.commitCache) >= maxCommitIDChecks {
		return false
	}

	if c.gitRepo == nil {
		r, closer, err := git.RepositoryFromContextOrOpen(c.ctx, c.repoOptional)
		if err != nil {
			log.Error("Unable to open repository: %s, error: %v", c.repoOptional.FullName(), err)
			return false
		}
		c.gitRepo, c.gitRepoCloser = r, closer
	}

	exist = c.gitRepo.IsReferenceExist(c.ctx, commitID)
	c.commitCache[commitID] = exist
	return exist
}
