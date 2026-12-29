// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package files

import (
	"fmt"
	"strings"

	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/reqctx"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/util"
)

// ErrCommitIDDoesNotMatch represents a "CommitIDDoesNotMatch" kind of error.
type ErrCommitIDDoesNotMatch struct {
	GivenCommitID   string
	CurrentCommitID string
}

// IsErrCommitIDDoesNotMatch checks if an error is a ErrCommitIDDoesNotMatch.
func IsErrCommitIDDoesNotMatch(err error) bool {
	_, ok := err.(ErrCommitIDDoesNotMatch)
	return ok
}

func (err ErrCommitIDDoesNotMatch) Error() string {
	return fmt.Sprintf("file CommitID does not match [given: %s, expected: %s]", err.GivenCommitID, err.CurrentCommitID)
}

// CherryPick cherry-picks or reverts a commit to the given repository, merge commits are applied relative to their first parent
func CherryPick(ctx reqctx.RequestContext, repo *repo_model.Repository, doer *user_model.User, commitID string, revert bool, opts *ApplyDiffPatchOptions) (*structs.FileResponse, error) {
	gitRepo, err := git.RepositoryFromRequestContext(ctx, repo)
	if err != nil {
		return nil, err
	}
	t, err := gitPatchPrepare(ctx, repo, gitRepo, doer, opts)
	if err != nil {
		return nil, err
	}
	defer t.Close()

	commit, err := gitRepo.GetCommit(ctx, commitID)
	if err != nil {
		return nil, err
	}
	parent, err := commit.ParentID(0)
	if err != nil {
		parent, err = git.CommitTree(ctx, t.gitRepo, doer.NewGitSig(), doer.NewGitSig(), commit.ID.Type().EmptyTree().String(), git.CommitTreeOpts{}) // git < 2.45 can not merge trees
		if err != nil {
			return nil, err
		}
	}

	base, right := parent.String(), commit.ID.String()

	if revert {
		right, base = base, right
	}

	treeHash, hasConflicts, conflictFiles, err := git.MergeTree(ctx, t.gitRepo, opts.LastCommitID, right, base)
	if err != nil {
		return nil, fmt.Errorf("failed to three-way merge %s onto %s: %w", right, opts.OldBranch, err)
	}
	if hasConflicts {
		return nil, util.ErrorWrapTranslatable(util.ErrConflict, "repo.editor.cherry_pick_conflict", strings.Join(conflictFiles, ", "))
	}

	headCommit, err := t.GetCommit(ctx, opts.LastCommitID)
	if err != nil {
		return nil, err
	}
	if treeHash == headCommit.TreeID.String() {
		return nil, util.ErrorWrapTranslatable(util.ErrUnprocessableContent, "nothing_has_been_changed")
	}

	opts.Message = util.IfZero(opts.Message, defaultCherryPickMessage(commit, makeGitUserSignature(doer, opts.Author, opts.Committer), revert))
	return gitPatchCommitPush(ctx, t, repo, gitRepo, doer, treeHash, opts)
}

func defaultCherryPickMessage(commit *git.Commit, author *git.Signature, revert bool) string {
	if revert {
		return "Revert \"" + commit.MessageTitle() + "\"\n\nThis reverts commit " + commit.ID.String() + "."
	}
	message := commit.MessageTitle() + "\n\n" + git.CommitMessageMerge(commit.MessageBody(), "(cherry picked from commit "+commit.ID.String()+")")
	if commit.Author.String() == author.String() {
		return message
	}
	return git.CommitMessageAddTrailer(message, git.CoAuthoredByTrailer, commit.Author.String())
}
