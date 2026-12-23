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
	"gitea.dev/modules/util"

	"github.com/hashicorp/golang-lru/v2/simplelru"
)

// scopedWorkflowCache caches a value per scoped-workflow source repo, keyed by source repo ID, and evicts the least recently used ones above maxSize.
// There is exactly one entry per source: a default-branch update is detected by SHA mismatch and overwrites the entry, so stale parses never accumulate.
type scopedWorkflowCache[T any] struct {
	mu      sync.Mutex
	entries *simplelru.LRU[int64, scopedWorkflowCacheEntry[T]]
	size    int
	maxSize int
}

type scopedWorkflowCacheEntry[T any] struct {
	sha   string // the default-branch SHA the value was read at
	value T
	size  int
}

func newScopedWorkflowCache[T any](maxSize int) *scopedWorkflowCache[T] {
	c := &scopedWorkflowCache[T]{maxSize: maxSize}
	c.entries, _ = simplelru.NewLRU(1024, func(_ int64, entry scopedWorkflowCacheEntry[T]) { c.size -= entry.size }) // it only fails for a non-positive size
	return c
}

func (c *scopedWorkflowCache[T]) get(repoID int64, sha string) (value T, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries.Get(repoID)
	if !ok || entry.sha != sha {
		return value, false
	}
	return entry.value, true
}

func (c *scopedWorkflowCache[T]) add(repoID int64, sha string, value T, size int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries.Remove(repoID)
	if size > c.maxSize {
		return // it would evict all others
	}
	c.size += size
	c.entries.Add(repoID, scopedWorkflowCacheEntry[T]{sha: sha, value: value, size: size})
	for c.size > c.maxSize {
		c.entries.RemoveOldest()
	}
}

type ScopedWorkflowName struct {
	EntryName   string
	DisplayName string
}

var (
	parsedScopedWorkflowCache = newScopedWorkflowCache[[]*actions_module.ParsedScopedWorkflow](64 * 1024 * 1024)
	// pages list the names of all sources, so they stay cached when the contents don't fit
	scopedWorkflowNameCache = newScopedWorkflowCache[[]ScopedWorkflowName](16 * 1024 * 1024)
)

func scopedWorkflowSourceSHA(ctx context.Context, sourceRepo *repo_model.Repository) (string, error) {
	branch, err := git_model.GetBranchExisting(ctx, sourceRepo.ID, sourceRepo.DefaultBranch)
	if err != nil {
		return "", fmt.Errorf("get source default branch: %w", err)
	}
	return branch.CommitID, nil
}

// LoadParsedScopedWorkflows returns the source repo's parsed scoped workflows at its current default-branch HEAD.
func LoadParsedScopedWorkflows(ctx context.Context, sourceRepo *repo_model.Repository) (sha string, parsed []*actions_module.ParsedScopedWorkflow, err error) {
	if sha, err = scopedWorkflowSourceSHA(ctx, sourceRepo); err != nil {
		return "", nil, err
	}
	parsed, err = loadParsedScopedWorkflowsAt(ctx, sourceRepo, sha)
	return sha, parsed, err
}

func loadParsedScopedWorkflowsAt(ctx context.Context, sourceRepo *repo_model.Repository, sha string) ([]*actions_module.ParsedScopedWorkflow, error) {
	if parsed, ok := parsedScopedWorkflowCache.get(sourceRepo.ID, sha); ok {
		// cache hit at the current default-branch HEAD
		return parsed, nil
	}

	// cache miss: open the source repo at the exact SHA we keyed on
	sourceGitRepo, err := git.OpenRepository(ctx, sourceRepo)
	if err != nil {
		return nil, fmt.Errorf("open source repo: %w", err)
	}
	defer sourceGitRepo.Close()

	sourceCommit, err := sourceGitRepo.GetCommit(ctx, sha)
	if err != nil {
		return nil, fmt.Errorf("get source commit %s: %w", sha, err)
	}
	parsed, err := actions_module.ParseScopedWorkflows(ctx, sourceGitRepo, sourceCommit)
	if err != nil {
		return nil, err
	}
	size := 0
	for _, p := range parsed {
		size += p.MemorySize()
	}
	parsedScopedWorkflowCache.add(sourceRepo.ID, sha, parsed, size)
	return parsed, nil
}

func ListScopedWorkflowNames(ctx context.Context, sourceRepo *repo_model.Repository) ([]ScopedWorkflowName, error) {
	sha, err := scopedWorkflowSourceSHA(ctx, sourceRepo)
	if err != nil {
		return nil, err
	}
	if names, ok := scopedWorkflowNameCache.get(sourceRepo.ID, sha); ok {
		return names, nil
	}
	parsed, err := loadParsedScopedWorkflowsAt(ctx, sourceRepo, sha)
	if err != nil {
		return nil, err
	}
	names, size := make([]ScopedWorkflowName, len(parsed)), 0
	for i, p := range parsed {
		names[i] = ScopedWorkflowName{EntryName: p.EntryName, DisplayName: util.EllipsisDisplayString(p.DisplayName, 255)}
		size += 32 + len(names[i].EntryName) + len(names[i].DisplayName)
	}
	scopedWorkflowNameCache.add(sourceRepo.ID, sha, names, size)
	return names, nil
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
