// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"errors"

	"gitea.dev/modules/git"
	"gitea.dev/modules/glob"
	"gitea.dev/modules/log"
)

// PathFilter evaluates the paths filters of all workflows triggered by one event.
// The workflows share the changed files and a matching budget, once it is used up the filters no longer skip workflows.
type PathFilter struct {
	budget glob.MatchBudget

	changedFilesLoaded bool
	changedFiles       []string
	changedFilesErr    error
}

func NewPathFilter() *PathFilter {
	return &PathFilter{budget: glob.DefaultMatchBudget}
}

func (f *PathFilter) IsExhausted() bool {
	return f.budget == 0
}

// getChangedFiles only runs git once, because base and head are the same for all workflows of an event
func (f *PathFilter) getChangedFiles(ctx context.Context, gitRepo *git.Repository, base, head string) ([]string, error) {
	if !f.changedFilesLoaded {
		f.changedFiles, f.changedFilesErr = gitRepo.GetFilesChangedBetween(ctx, base, head)
		f.changedFilesLoaded = true
	}
	return f.changedFiles, f.changedFilesErr
}

// detect evaluates the paths and paths-ignore filters, it must only be called if the event satisfies all other filters
func (f *PathFilter) detect(ctx context.Context, gitRepo *git.Repository, acts map[string][]string, base, head string) detectResult {
	for _, cond := range []string{"paths", "paths-ignore"} {
		values, ok := acts[cond]
		if !ok || f.IsExhausted() {
			continue
		}
		changedFiles, err := f.getChangedFiles(ctx, gitRepo, base, head)
		if errors.Is(err, git.ErrTooManyChangedFiles) {
			f.budget = 0
			return detectMatched
		} else if err != nil {
			log.Error("GetFilesChangedBetween [base: %s, head: %s]: %v", base, head, err)
			return detectNotApplicable
		}
		if !matchesWorkflowFilter(cond, values, changedFiles, &f.budget) {
			return detectFilteredOut
		}
	}
	return detectMatched
}
