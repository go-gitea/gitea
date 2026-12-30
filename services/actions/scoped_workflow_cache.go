// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"fmt"
	"sync"

	git_model "gitea.dev/models/git"
	repo_model "gitea.dev/models/repo"
	actions_module "gitea.dev/modules/actions"
	"gitea.dev/modules/git"

	"github.com/hashicorp/golang-lru/v2/simplelru"
)

// scopedWorkflowCache caches the parsed workflows per scoped-workflow source repo, keyed by source repo ID, and evicts the least recently used ones above maxSize.
// There is exactly one entry per source: a default-branch update is detected by SHA mismatch and overwrites the entry, so stale parses never accumulate.
type scopedWorkflowCache struct {
	mu      sync.Mutex
	entries *simplelru.LRU[int64, scopedWorkflowCacheEntry]
	size    int
	maxSize int
}

type scopedWorkflowCacheEntry struct {
	sha    string // the default-branch SHA the parse was read at
	parsed []*actions_module.ParsedScopedWorkflow
	size   int
}

func newScopedWorkflowCache(maxSize int) *scopedWorkflowCache {
	c := &scopedWorkflowCache{maxSize: maxSize}
	c.entries, _ = simplelru.NewLRU(1024, func(_ int64, entry scopedWorkflowCacheEntry) { c.size -= entry.size }) // it only fails for a non-positive size
	return c
}

func (c *scopedWorkflowCache) get(repoID int64, sha string) (parsed []*actions_module.ParsedScopedWorkflow, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries.Get(repoID)
	if !ok || entry.sha != sha {
		return nil, false
	}
	return entry.parsed, true
}

func (c *scopedWorkflowCache) add(repoID int64, sha string, parsed []*actions_module.ParsedScopedWorkflow, size int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries.Remove(repoID)
	if size > c.maxSize {
		return // it would evict all others
	}
	c.size += size
	c.entries.Add(repoID, scopedWorkflowCacheEntry{sha: sha, parsed: parsed, size: size})
	for c.size > c.maxSize {
		c.entries.RemoveOldest()
	}
}

var parsedScopedWorkflowCache = newScopedWorkflowCache(64 * 1024 * 1024)

// LoadParsedScopedWorkflows returns the source repo's parsed scoped workflows at its current default-branch HEAD.
func LoadParsedScopedWorkflows(ctx context.Context, sourceRepo *repo_model.Repository) (sha string, parsed []*actions_module.ParsedScopedWorkflow, err error) {
	branch, err := git_model.GetBranchExisting(ctx, sourceRepo.ID, sourceRepo.DefaultBranch)
	if err != nil {
		return "", nil, fmt.Errorf("get source default branch: %w", err)
	}
	sha = branch.CommitID

	if parsed, ok := parsedScopedWorkflowCache.get(sourceRepo.ID, sha); ok {
		// cache hit at the current default-branch HEAD
		return sha, parsed, nil
	}

	// cache miss: open the source repo at the exact SHA we keyed on
	sourceGitRepo, err := git.OpenRepository(ctx, sourceRepo)
	if err != nil {
		return "", nil, fmt.Errorf("open source repo: %w", err)
	}
	defer sourceGitRepo.Close()

	sourceCommit, err := sourceGitRepo.GetCommit(ctx, sha)
	if err != nil {
		return "", nil, fmt.Errorf("get source commit %s: %w", sha, err)
	}
	parsed, err = actions_module.ParseScopedWorkflows(ctx, sourceGitRepo, sourceCommit)
	if err != nil {
		return "", nil, err
	}
	size := 0
	for _, p := range parsed {
		size += p.MemorySize()
	}
	parsedScopedWorkflowCache.add(sourceRepo.ID, sha, parsed, size)
	return sha, parsed, nil
}

// ScopedWorkflowContent returns one scoped workflow's raw content (by entry name) at the source repo's current default-branch HEAD, or nil if no such workflow exists there.
func ScopedWorkflowContent(ctx context.Context, sourceRepo *repo_model.Repository, entryName string) ([]byte, error) {
	_, parsed, err := LoadParsedScopedWorkflows(ctx, sourceRepo)
	if err != nil {
		return nil, err
	}
	for _, p := range parsed {
		if p.EntryName == entryName {
			return p.Content, nil
		}
	}
	return nil, nil
}
