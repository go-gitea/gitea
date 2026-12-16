// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package renderhelper

import (
	"context"
	"io"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup"
)

var maxCommitIDChecks = 200 // Allow one ID per commit on two default commit graph pages.

type commitCacheKey struct{}

type commitLookup struct {
	repoID   int64
	commitID string
}

type commitChecker struct {
	ctx          context.Context
	commitCache  map[commitLookup]bool
	repoOptional *repo_model.Repository

	gitRepo       *git.Repository
	gitRepoCloser io.Closer
}

func newCommitChecker(ctx context.Context, repo *repo_model.Repository) *commitChecker {
	return &commitChecker{
		ctx:          ctx,
		commitCache:  markup.RequestLookupCache[commitLookup](ctx, commitCacheKey{}),
		repoOptional: repo,
	}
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
	key := commitLookup{c.repoOptional.ID, commitID}
	if exist, ok := c.commitCache[key]; ok {
		return exist
	}
	if len(c.commitCache) >= maxCommitIDChecks {
		return false
	}

	if c.gitRepo == nil {
		r, closer, err := git.RepositoryFromContextOrOpen(c.ctx, c.repoOptional)
		if err != nil {
			log.Error("Unable to open repository: %s, error: %v", c.repoOptional.FullName(), err)
			c.commitCache[key] = false
			return false
		}
		c.gitRepo, c.gitRepoCloser = r, closer
	}

	exist := c.gitRepo.IsReferenceExist(c.ctx, commitID)
	c.commitCache[key] = exist
	return exist
}
