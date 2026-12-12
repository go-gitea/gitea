// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/log"
)

// doMergeCommit merges sourceBranch into the current HEAD with --no-ff --no-commit and creates the signed merge commit.
func doMergeCommit(ctx *mergeContext, sourceBranch string, mergeStyle repo_model.MergeStyle, message string) error {
	cmd := gitcmd.NewCommand("merge", "--no-ff", "--no-commit").AddDynamicArguments(sourceBranch)
	if err := runMergeCommand(ctx, mergeStyle, cmd); err != nil {
		log.Error("%-v Unable to merge %s into base: %v", ctx.pr, sourceBranch, err)
		return err
	}

	if err := commitAndSignNoAuthor(ctx, message); err != nil {
		log.Error("%-v Unable to make final commit: %v", ctx.pr, err)
		return err
	}
	return nil
}

// doMergeStyleMerge merges the tracking branch into the current HEAD - which is assumed to be the staging branch (equal to the pr.BaseBranch)
func doMergeStyleMerge(ctx *mergeContext, message string) error {
	return doMergeCommit(ctx, tmpRepoTrackingBranch, repo_model.MergeStyleMerge, message)
}
