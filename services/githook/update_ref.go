// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package githook

import (
	"context"
	"fmt"
	"strings"

	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/log"
	"gitea.dev/modules/private"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/util"
)

// Init registers UpdateRefWithHooks for the services which cannot depend on this package
func Init() error {
	repo_module.RegisterRefUpdater(UpdateRefWithHooks)
	return nil
}

// UpdateRefWithHooks updates refs of a repository whose new commits are already in it,
// running the same checks, custom hooks, post-receive processing and auto maintenance as a push, without running "git push".
func UpdateRefWithHooks(ctx context.Context, opts *repo_module.UpdateRefOptions) error {
	gitRepo, err := git.OpenRepository(ctx, opts.Repo)
	if err != nil {
		return err
	}
	defer gitRepo.Close()
	permission, err := access_model.GetDoerRepoPermission(ctx, opts.Repo, opts.Doer)
	if err != nil {
		return err
	}

	receiveOpts := &ReceiveOptions{
		HookOptions: private.HookOptions{UserID: opts.Doer.ID, UserName: opts.Doer.Name, PullRequestID: opts.PullRequestID},
		Repo:        opts.Repo,
		GitRepo:     gitRepo,
		Doer:        opts.Doer,
		Permission:  permission,
	}
	var refLines strings.Builder
	for _, update := range opts.Updates {
		if !update.RefName.IsBranch() && !update.RefName.IsTag() {
			return fmt.Errorf("unsupported ref %s", update.RefName)
		}
		receiveOpts.OldCommitIDs = append(receiveOpts.OldCommitIDs, update.OldCommitID)
		receiveOpts.NewCommitIDs = append(receiveOpts.NewCommitIDs, update.NewCommitID)
		receiveOpts.RefFullNames = append(receiveOpts.RefFullNames, update.RefName)
		fmt.Fprintf(&refLines, "%s %s %s\n", update.OldCommitID, update.NewCommitID, update.RefName)
	}

	if err := PreReceive(ctx, receiveOpts); err != nil {
		if userMsg, _ := util.ErrorUnwrapForUser(err); userMsg != "" {
			return &git.ErrPushRejected{Message: userMsg, Err: err}
		}
		return err
	}
	if output, err := git.RunCustomHooks(ctx, opts.Repo, "pre-receive", nil, refLines.String(), opts.Env); err != nil {
		return git.NewErrPushRejectedByHook(output, err)
	}
	for _, update := range opts.Updates {
		if output, err := git.RunCustomHooks(ctx, opts.Repo, "update", []string{update.RefName.String(), update.OldCommitID, update.NewCommitID}, "", opts.Env); err != nil {
			return git.NewErrPushRejectedByHook(output, err)
		}
	}

	if err := updateRefsAtomically(ctx, opts.Repo, opts.Updates); err != nil {
		return err
	}

	// the refs are updated, so the failures below cannot undo it, like the post-receive hook of a push
	PostReceive(ctx, receiveOpts)
	if _, err := git.RunCustomHooks(ctx, opts.Repo, "post-receive", nil, refLines.String(), opts.Env); err != nil {
		log.Error("Failed to run post-receive hooks of %-v: %v", opts.Repo, err)
	}
	if err := gitcmd.NewCommand("update-server-info").WithRepo(opts.Repo).RunWithStderr(ctx); err != nil {
		log.Error("Failed to update server info of %-v: %v", opts.Repo, err)
	}
	if err := git.RunAutoMaintenance(ctx, opts.Repo); err != nil {
		log.Error("Failed to run auto maintenance of %-v: %v", opts.Repo, err)
	}
	return nil
}

// updateRefsAtomically updates all refs or none, and fails when a ref no longer points to its old commit
func updateRefsAtomically(ctx context.Context, repo *repo_model.Repository, updates []repo_module.RefUpdate) error {
	var stdin strings.Builder
	stdin.WriteString("start\n")
	for _, update := range updates {
		fmt.Fprintf(&stdin, "update %s %s %s\n", update.RefName, update.NewCommitID, update.OldCommitID)
	}
	stdin.WriteString("prepare\ncommit\n")
	err := gitcmd.NewCommand("update-ref", "--stdin").WithRepo(repo).WithStdinBytes(stdin.String()).RunWithStderr(ctx)
	if err == nil {
		return nil
	}
	if stderr := err.Stderr(); strings.Contains(stderr, "but expected") || strings.Contains(stderr, "unable to resolve reference") || strings.Contains(stderr, "reference already exists") {
		return &git.ErrPushOutOfDate{StdErr: stderr, Err: err}
	}
	return err
}
