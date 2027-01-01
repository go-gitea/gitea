// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"fmt"
	"slices"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/unit"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
	gitea_ctx "gitea.dev/services/context"
)

type ContainedLinks struct { // TODO: better name?
	Branches      []*namedLink `json:"branches"`
	Tags          []*namedLink `json:"tags"`
	PullRequests  []*namedLink `json:"pull_requests"`
	DefaultBranch string       `json:"default_branch"`
}

type namedLink struct { // TODO: better name?
	Name    string `json:"name"`
	WebLink string `json:"web_link"`
}

// LoadBranchesAndTags creates a new repository branch
func LoadBranchesAndTags(ctx context.Context, baseRepo *gitea_ctx.Repository, commitSHA string) (*ContainedLinks, error) {
	containedTags, err := baseRepo.GitRepo.ListOccurrences(ctx, "tag", commitSHA)
	if err != nil {
		return nil, fmt.Errorf("encountered a problem while querying %s: %w", "tags", err)
	}
	containedBranches, err := baseRepo.GitRepo.ListOccurrences(ctx, "branch", commitSHA)
	if err != nil {
		return nil, fmt.Errorf("encountered a problem while querying %s: %w", "branches", err)
	}

	result := &ContainedLinks{
		DefaultBranch: baseRepo.Repository.DefaultBranch,
		Branches:      make([]*namedLink, 0, len(containedBranches)),
		Tags:          make([]*namedLink, 0, len(containedTags)),
		PullRequests:  []*namedLink{},
	}
	for _, tag := range containedTags {
		// TODO: Use a common method to get the link to a branch/tag instead of hard-coding it here
		result.Tags = append(result.Tags, &namedLink{
			Name:    tag,
			WebLink: fmt.Sprintf("%s/src/tag/%s", baseRepo.RepoLink, util.PathEscapeSegments(tag)),
		})
	}
	for _, branch := range containedBranches {
		result.Branches = append(result.Branches, &namedLink{
			Name:    branch,
			WebLink: fmt.Sprintf("%s/src/branch/%s", baseRepo.RepoLink, util.PathEscapeSegments(branch)),
		})
	}
	// every later pull request's head contains a commit of the default branch
	if baseRepo.Permission.CanRead(unit.TypePullRequests) && !slices.Contains(containedBranches, baseRepo.Repository.DefaultBranch) {
		if result.PullRequests, err = loadContainingPullRequests(ctx, baseRepo, commitSHA); err != nil {
			return nil, fmt.Errorf("encountered a problem while querying %s: %w", "pull requests", err)
		}
	}
	return result, nil
}

// loadContainingPullRequests links the open or merged pull requests whose head contains the commit and whose merge base does not
func loadContainingPullRequests(ctx context.Context, baseRepo *gitea_ctx.Repository, commitSHA string) ([]*namedLink, error) {
	commit, err := baseRepo.GitRepo.GetCommit(ctx, commitSHA)
	if err != nil {
		return nil, err
	}
	indexes, err := baseRepo.GitRepo.ListPullIndexesContaining(ctx, commit.ID.String(), 10)
	if err != nil {
		return nil, err
	}
	pulls, err := issues_model.GetOpenOrMergedPullRequestsByIndexes(ctx, baseRepo.Repository.ID, indexes)
	if err != nil {
		return nil, err
	}
	links := make([]*namedLink, 0, len(pulls))
	for _, pull := range pulls {
		// a commit in the merge base came from the base branch, e.g. a pull request on top of another one's branch
		if pull.MergeBase == commit.ID.String() {
			continue
		}
		mergeBase, err := baseRepo.GitRepo.GetCommit(ctx, pull.MergeBase)
		if err != nil {
			if !git.IsErrNotExist(err) {
				log.Error("GetCommit(%s) for the merge base of pull request %d: %v", pull.MergeBase, pull.ID, err)
			}
			continue
		}
		inBase, err := mergeBase.HasPreviousCommit(ctx, baseRepo.GitRepo, commit.ID)
		if err != nil {
			log.Error("HasPreviousCommit(%s, %s) for pull request %d: %v", pull.MergeBase, commit.ID, pull.ID, err)
			continue
		}
		if inBase {
			continue
		}
		links = append(links, &namedLink{
			Name:    fmt.Sprintf("#%d", pull.Index),
			WebLink: fmt.Sprintf("%s/pulls/%d", baseRepo.RepoLink, pull.Index),
		})
	}
	return links, nil
}
