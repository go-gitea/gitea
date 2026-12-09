// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package renderhelper

import (
	"context"
	"io"
	"sync"
	"time"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/reqctx"
)

const (
	maxCommitIDChecks           = 200 // per document, each check is a git round trip, a missing ID rescans the object directories
	maxCommitIDChecksPerRequest = 1000
	maxCommitIDCheckDuration    = time.Second // per request, a missing ID takes longer the more loose objects the repository has
)

type repoCommitID struct {
	repoID   int64
	commitID string
}

type commitIDChecks struct {
	mu       sync.Mutex
	results  map[repoCommitID]bool
	duration time.Duration
}

type commitIDChecksKey struct{}

type commitChecker struct {
	ctx          context.Context
	checks       *commitIDChecks
	checkCount   int
	repoOptional *repo_model.Repository

	gitRepo       *git.Repository
	gitRepoCloser io.Closer
	batch         git.CatFileBatch
	batchCloser   func()
}

func newCommitChecker(ctx context.Context, repo *repo_model.Repository) *commitChecker {
	checks := &commitIDChecks{results: map[repoCommitID]bool{}}
	if store := reqctx.GetRequestDataStore(ctx); store != nil {
		if shared, ok := store.GetContextValue(commitIDChecksKey{}).(*commitIDChecks); ok {
			checks = shared
		} else {
			store.SetContextValue(commitIDChecksKey{}, checks)
		}
	}
	return &commitChecker{ctx: ctx, checks: checks, repoOptional: repo}
}

func (c *commitChecker) Close() error {
	c.checks.mu.Lock()
	defer c.checks.mu.Unlock()
	if c.batchCloser != nil {
		c.batchCloser()
		c.batch, c.batchCloser = nil, nil
	}
	if c.gitRepoCloser != nil {
		return c.gitRepoCloser.Close()
	}
	return nil
}

func (c *commitChecker) IsCommitIDExisting(commitID string) bool {
	if c.repoOptional == nil {
		return false
	}
	c.checks.mu.Lock()
	defer c.checks.mu.Unlock()
	key := repoCommitID{repoID: c.repoOptional.ID, commitID: commitID}
	exist, inCache := c.checks.results[key]
	if inCache {
		return exist
	}
	if c.checkCount >= maxCommitIDChecks || len(c.checks.results) >= maxCommitIDChecksPerRequest || c.checks.duration >= maxCommitIDCheckDuration {
		return false // too many hash-like words, leave the remaining ones as plain text
	}
	c.checkCount++

	if c.gitRepo == nil {
		r, closer, err := git.RepositoryFromContextOrOpen(c.ctx, c.repoOptional)
		if err != nil {
			log.Error("Unable to open repository: %s, error: %v", c.repoOptional.FullName(), err)
			return false
		}
		c.gitRepo, c.gitRepoCloser = r, closer
	}
	if c.batch == nil {
		var err error
		if c.batch, c.batchCloser, err = c.gitRepo.CatFileBatch(); err != nil { // held until Close, the shared one may be busy with a blob reader
			log.Error("Unable to open CatFileBatch: %s, error: %v", c.repoOptional.FullName(), err)
			return false
		}
	}

	start := time.Now()
	_, err := c.batch.QueryInfo(commitID)
	exist = err == nil
	c.checks.duration += time.Since(start)
	c.checks.results[key] = exist
	return exist
}
