// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package githook

import (
	"context"
	"errors"
	"fmt"

	audit_model "gitea.dev/models/audit"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/private"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
	pull_service "gitea.dev/services/pull"
	repo_service "gitea.dev/services/repository"
)

func postReceiveCollectPushUpdates(opts *ReceiveOptions) []*repo_module.PushUpdateOptions {
	updates := make([]*repo_module.PushUpdateOptions, 0, len(opts.OldCommitIDs))
	for i := range opts.OldCommitIDs {
		refFullName := opts.RefFullNames[i]

		// Only trigger activity updates for changes to branches or
		// tags.  Updates to other refs (eg, refs/notes, refs/changes,
		// or other less-standard refs spaces are ignored since there
		// may be a very large number of them).
		if refFullName.IsBranch() || refFullName.IsTag() {
			option := &repo_module.PushUpdateOptions{
				RefFullName:  refFullName,
				OldCommitID:  opts.OldCommitIDs[i],
				NewCommitID:  opts.NewCommitIDs[i],
				PusherID:     opts.UserID,
				PusherName:   opts.UserName,
				RepoUserName: opts.Repo.OwnerName,
				RepoName:     opts.Repo.Name,
			}
			updates = append(updates, option)
		}
	}
	return updates
}

func postReceiveSyncDatabaseBranches(ctx context.Context, opts *ReceiveOptions, updates []*repo_module.PushUpdateOptions) {
	branchNames := make([]string, 0, len(updates))
	for _, update := range updates {
		if !update.RefFullName.IsBranch() {
			continue
		}
		branchNames = append(branchNames, update.RefFullName.BranchName())
		if !update.IsDelRef() {
			pull_service.UpdatePullsRefs(ctx, opts.Doer, opts.Repo, update.RefFullName.BranchName(), opts.PullRequestID)
		}
	}

	if len(branchNames) == 0 {
		return
	}

	pusherID, err := branchPusherID(ctx, opts, branchNames[0])
	if err != nil {
		log.Error("failed to get the last pusher of branch %s: %v", branchNames[0], err)
	}
	if err := repo_service.SyncBranchesToDB(ctx, opts.Repo, pusherID, opts.GitRepo, branchNames); err != nil {
		log.Error("failed to sync branch to DB: %v", err)
	}
}

// branchPusherID keeps the last pusher on "update branch", which adds no content of its doer
func branchPusherID(ctx context.Context, opts *ReceiveOptions, branchName string) (int64, error) {
	if opts.PullRequestID == 0 {
		return opts.UserID, nil
	}
	pr, err := issues_model.GetPullRequestByID(ctx, opts.PullRequestID)
	if err != nil || pr.HeadRepoID != opts.Repo.ID || pr.HeadBranch != branchName {
		return opts.UserID, err
	}
	rule, err := git_model.GetFirstMatchProtectedBranchRule(ctx, pr.BaseRepoID, pr.BaseBranch)
	if err != nil || rule == nil || !rule.RequireLastPushApproval {
		return opts.UserID, err // without the rule, the base branch may hold content that nobody else approved
	}
	branch, err := git_model.GetBranchExisting(ctx, pr.HeadRepoID, pr.HeadBranch)
	if err != nil {
		return opts.UserID, err
	}
	return branch.PusherID, nil
}

// PostReceive updates the database and services for the received refs.
// The refs are already updated, so errors are only logged.
func PostReceive(ctx context.Context, opts *ReceiveOptions) {
	updates := postReceiveCollectPushUpdates(opts)
	postReceiveUpdateRepoByOptions(ctx, opts) // push options are only honored while the repo is still empty
	postReceiveSyncDatabaseBranches(ctx, opts, updates)

	// handle async updates (e.g.: notification, cache management, repo update time, etc.)
	if err := repo_service.PushUpdates(updates...); err != nil {
		log.Error("failed to push updates: %v", err)
	}
}

func postReceiveUpdateRepoByOptions(ctx context.Context, opts *ReceiveOptions) {
	repo := opts.Repo
	isPrivate := opts.GitPushOptions.Bool(private.GitPushOptionRepoPrivate)
	isTemplate := opts.GitPushOptions.Bool(private.GitPushOptionRepoTemplate)
	// Handle Push Options
	if !isPrivate.Has() && !isTemplate.Has() {
		return
	}

	if !opts.Permission.IsAdmin() {
		return
	}

	// Only honor these options while the repo is still empty (the push-to-create
	// case). On a populated repo a bare "git push -o repo.private=..." would
	// silently flip visibility, bypassing the audit log, webhooks and notifications.
	if !repo.IsEmpty {
		return
	}

	// The repo is empty and being initialized by this push, so there is no
	// dependent state (webhooks, notifications, visibility fan-out) to reconcile
	// yet; setting the flags directly is sufficient in this push-to-create case.
	if isPrivate.Has() && repo.IsPrivate != isPrivate.Value() &&
		(isPrivate.Value() || !setting.Repository.ForcePrivate || opts.Doer.IsAdmin) {
		repo.IsPrivate = isPrivate.Value()
		if err := repo_model.UpdateRepositoryColsNoAutoTime(ctx, repo, "is_private"); err != nil {
			log.Error("failed to update repo is_private: %v", err)
		} else {
			audit.RecordAs(ctx, opts.Doer, audit_model.RepositoryVisibility, repo, "visibility", repo.IsPrivate)
		}
	}
	if isTemplate.Has() && repo.IsTemplate != isTemplate.Value() {
		repo.IsTemplate = isTemplate.Value()
		if err := repo_model.UpdateRepositoryColsNoAutoTime(ctx, repo, "is_template"); err != nil {
			log.Error("failed to update repo is_template: %v", err)
		}
	}
}

// PullRequestLinks returns the links to create or view a pull request for the pushed branches.
// wasEmpty is whether the repository was empty before the push.
func PullRequestLinks(ctx context.Context, opts *ReceiveOptions, wasEmpty bool) (*private.HookPostReceiveResult, error) {
	repo := opts.Repo
	if wasEmpty && !repo.IsFork {
		return &private.HookPostReceiveResult{}, nil
	}
	results := make([]private.HookPostReceiveBranchResult, 0, len(opts.OldCommitIDs))
	baseRepo := repo
	if repo.IsFork {
		if err := repo.GetBaseRepo(ctx); err != nil {
			return nil, fmt.Errorf("failed to load base repo: %v", err)
		}
		if repo.BaseRepo.AllowsPulls(ctx) {
			baseRepo = repo.BaseRepo
		}
	}

	if !baseRepo.AllowsPulls(ctx) {
		// We can stop there's no need to go any further
		return &private.HookPostReceiveResult{}, nil
	}

	// Now handle the pull request notification trailers
	for i := range opts.OldCommitIDs {
		refFullName := opts.RefFullNames[i]
		newCommitID := opts.NewCommitIDs[i]

		// If we've pushed a branch (and not deleted it)
		if !git.IsEmptyObjectID(newCommitID) && refFullName.IsBranch() {
			branch := refFullName.BranchName()

			if branch == baseRepo.DefaultBranch && !repo.IsFork {
				// If our branch is the default branch of an unforked repo - there's no PR to create or refer to
				results = append(results, private.HookPostReceiveBranchResult{})
				continue
			}

			pr, err := issues_model.GetUnmergedPullRequest(ctx, repo.ID, baseRepo.ID, branch, baseRepo.DefaultBranch, issues_model.PullRequestFlowGithub)
			if err != nil && !errors.Is(err, util.ErrNotExist) {
				return nil, fmt.Errorf("failed to get active PR for branch %s: %v", branch, err)
			}
			if pr == nil {
				results = append(results, private.HookPostReceiveBranchResult{
					Message: setting.Git.PullRequestPushMessage && baseRepo.AllowsPulls(ctx),
					Create:  true,
					Branch:  branch,
					URL:     fmt.Sprintf("%s/pulls/new/%s", repo.HTMLURL(), util.PathEscapeSegments(branch)),
				})
			} else {
				results = append(results, private.HookPostReceiveBranchResult{
					Message: setting.Git.PullRequestPushMessage && baseRepo.AllowsPulls(ctx),
					Create:  false,
					Branch:  branch,
					URL:     fmt.Sprintf("%s/pulls/%d", baseRepo.HTMLURL(), pr.Index),
				})
			}
		}
	}
	return &private.HookPostReceiveResult{Results: results}, nil
}
