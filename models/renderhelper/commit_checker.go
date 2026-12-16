// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package renderhelper

import (
	"context"
	"io"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
)

// maxCommitIDChecks is the number of distinct hash-like words that one render looks up in git, the rest are not linked
const maxCommitIDChecks = 200

type commitChecker struct {
	ctx          context.Context
	commitCache  map[string]bool
	repoOptional *repo_model.Repository

	gitRepo       *git.Repository
	gitRepoCloser io.Closer
}

func newCommitChecker(ctx context.Context, repo *repo_model.Repository) *commitChecker {
	return &commitChecker{ctx: ctx, commitCache: make(map[string]bool), repoOptional: repo}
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
