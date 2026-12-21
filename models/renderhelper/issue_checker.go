// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package renderhelper

import (
	"context"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/markup"
)

var maxIssueIndexChecks = 200

type issueCacheKey struct{}

type issueLookup struct {
	repoID int64
	index  int64
}

type issueChecker struct {
	ctx          context.Context
	issueCache   map[issueLookup]bool
	repoOptional *repo_model.Repository
}

func newIssueChecker(ctx context.Context, repo *repo_model.Repository) *issueChecker {
	return &issueChecker{
		ctx:          ctx,
		issueCache:   markup.RequestLookupCache[issueLookup](ctx, issueCacheKey{}),
		repoOptional: repo,
	}
}

// IsIssueIndexExisting reports false only when the issue is known not to exist, so links are kept when it can't be checked
func (c *issueChecker) IsIssueIndexExisting(index int64) bool {
	isExisting := markup.DefaultRenderHelperFuncs.IsRepoIssueIndexExisting
	if c.repoOptional == nil || isExisting == nil {
		return true
	}
	key := issueLookup{c.repoOptional.ID, index}
	if exist, ok := c.issueCache[key]; ok {
		return exist
	}
	if len(c.issueCache) >= maxIssueIndexChecks {
		return true
	}
	exist := isExisting(c.ctx, c.repoOptional.ID, index)
	c.issueCache[key] = exist
	return exist
}
