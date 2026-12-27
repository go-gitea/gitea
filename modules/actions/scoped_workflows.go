// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"slices"

	"gitea.dev/modules/actions/jobparser"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	webhook_module "gitea.dev/modules/webhook"
)

// ListScopedWorkflows lists scoped workflow files (under SCOPED_WORKFLOW_DIRS) at the given commit.
func ListScopedWorkflows(ctx context.Context, gitRepo *git.Repository, commit *git.Commit) (string, git.Entries, error) {
	return listWorkflowsInDirs(ctx, gitRepo, commit, setting.Actions.ScopedWorkflowDirs)
}

// ParsedScopedWorkflow is one scoped workflow's source-side parse result
type ParsedScopedWorkflow struct {
	EntryName   string
	DisplayName string             // the workflow `name:` or base file name
	Content     []byte             // raw content of the workflow file
	Events      []*jobparser.Event // decoded `on:` events
}

// MemorySize estimates the memory the parse result occupies, decoded events can be much larger than their source.
func (p *ParsedScopedWorkflow) MemorySize() int {
	size := 1024 + len(p.EntryName) + len(p.DisplayName) + cap(p.Content)
	for _, evt := range p.Events {
		size += 128 + len(evt.Name)
		for cond, patterns := range evt.Acts() {
			size += 256 + len(cond)
			for _, pattern := range patterns {
				size += 32 + len(pattern)
			}
		}
	}
	return size
}

// ParseScopedWorkflows lists and parses the scoped workflow files at sourceCommit (under SCOPED_WORKFLOW_DIRS).
func ParseScopedWorkflows(ctx context.Context, gitRepo *git.Repository, sourceCommit *git.Commit) ([]*ParsedScopedWorkflow, error) {
	_, entries, err := ListScopedWorkflows(ctx, gitRepo, sourceCommit)
	if err != nil {
		return nil, err
	}

	parsed := make([]*ParsedScopedWorkflow, 0, len(entries))
	for _, entry := range entries {
		content, err := GetContentFromEntry(ctx, gitRepo, entry)
		if err != nil {
			return nil, err
		}

		// one workflow may have multiple events
		events, err := GetEventsFromContent(content)
		if err != nil {
			log.Warn("ignore invalid scoped workflow %q: %v", entry.Name(), err)
			continue
		}
		parsed = append(parsed, &ParsedScopedWorkflow{
			EntryName:   entry.Name(),
			DisplayName: WorkflowDisplayName(entry.Name(), content),
			Content:     content,
			Events:      slices.DeleteFunc(events, (*jobparser.Event).IsSchedule), // not a target for scoped workflows
		})
	}
	return parsed, nil
}

// MatchScopedWorkflows evaluates already-parsed scoped workflows against one consuming event.
// It returns the workflows whose `on:` matches, and those that matched the event but were excluded by a branch/paths filter (filtered).
func MatchScopedWorkflows(
	ctx context.Context,
	parsed []*ParsedScopedWorkflow,
	sourceCommitSHA string,
	consumerGitRepo *git.Repository,
	consumerCommit *git.Commit,
	inputEvent webhook_module.HookEventType,
	payload api.Payloader,
	pathFilter *PathFilter,
) (matched, filtered []*DetectedWorkflow) {
	for _, p := range parsed {
		for _, evt := range p.Events {
			dwf := &DetectedWorkflow{
				EntryName:       p.EntryName,
				TriggerEvent:    evt,
				Content:         p.Content,
				SourceCommitSHA: sourceCommitSHA,
			}
			switch detectWorkflowMatch(ctx, consumerGitRepo, consumerCommit, inputEvent, payload, evt, pathFilter) {
			case detectMatched:
				matched = append(matched, dwf)
			case detectFilteredOut:
				filtered = append(filtered, dwf)
			case detectNotApplicable:
			}
		}
	}
	return matched, filtered
}
