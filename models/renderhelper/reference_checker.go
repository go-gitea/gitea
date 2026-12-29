// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package renderhelper

import (
	"context"
	"math"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup"
)

var maxCommitIDChecks = 200 // Allow one ID per commit on two default commit graph pages.

type (
	commitCacheKey        struct{}
	maxIssueIndexCacheKey struct{}
)

type commitLookup struct {
	repoID   int64
	commitID string
}

type referenceChecker struct {
	ctx                context.Context
	commitCache        map[commitLookup]bool
	maxIssueIndexCache map[int64]int64 // by repo ID
	repoOptional       *repo_model.Repository

	gitRepo *git.Repository
}

func newReferenceChecker(ctx context.Context, repo *repo_model.Repository) referenceChecker {
	return referenceChecker{
		ctx:                ctx,
		commitCache:        markup.RequestLookupCache[commitLookup, bool](ctx, commitCacheKey{}),
		maxIssueIndexCache: markup.RequestLookupCache[int64, int64](ctx, maxIssueIndexCacheKey{}),
		repoOptional:       repo,
	}
}

func (c *referenceChecker) CleanUp() {
	if c.gitRepo != nil {
		_ = c.gitRepo.Close()
	}
}

func (c *referenceChecker) IsCommitIDExisting(commitID string) bool {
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
		r, err := git.OpenRepositoryFromContext(c.ctx, c.repoOptional)
		if err != nil {
			log.Error("Unable to open repository: %s, error: %v", c.repoOptional.FullName(), err)
			c.commitCache[key] = false
			return false
		}
		c.gitRepo = r
	}

	exist := c.gitRepo.IsReferenceExist(c.ctx, commitID)
	c.commitCache[key] = exist
	return exist
}

// IsIssueIndexExisting ignores deletions, detecting them needs a query per index
func (c *referenceChecker) IsIssueIndexExisting(index int64) bool {
	if index < 1 {
		return false
	}
	if c.repoOptional == nil || index <= int64(c.repoOptional.NumIssues+c.repoOptional.NumPulls) { // the count never exceeds the highest index
		return true
	}
	maxIndex, ok := c.maxIssueIndexCache[c.repoOptional.ID]
	if !ok {
		if _, err := db.GetEngine(c.ctx).Select("MAX(`index`)").Table("issue").Where("repo_id=?", c.repoOptional.ID).Get(&maxIndex); err != nil {
			log.Error("Unable to get max issue index of %s: %v", c.repoOptional.FullName(), err)
			maxIndex = math.MaxInt64
		}
		c.maxIssueIndexCache[c.repoOptional.ID] = maxIndex
	}
	return index <= maxIndex
}
