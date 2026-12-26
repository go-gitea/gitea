// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package githook

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/private"
	"gitea.dev/modules/util"
	"gitea.dev/services/agit"
	pull_service "gitea.dev/services/pull"
)

// ReceiveOptions are the pushed refs and the pusher with its loaded permission, for the pre-receive and post-receive hooks
type ReceiveOptions struct {
	private.HookOptions

	Repo       *repo_model.Repository
	GitRepo    *git.Repository
	Doer       *user_model.User
	Permission access_model.Permission
}

type preReceiveContext struct {
	context.Context
	*ReceiveOptions
	env []string

	// this context should only contain shared variables, mutable variables like "current branch name" shouldn't be put here
	canWriteCodeUnitCached *bool
	protectedTags          []*git_model.ProtectedTag
	hasImmutableTagsCached *bool
}

func (ctx *preReceiveContext) canWriteCodeUnit() bool {
	if ctx.canWriteCodeUnitCached == nil {
		ctx.canWriteCodeUnitCached = new(ctx.Permission.CanWrite(unit.TypeCode))
	}
	return *ctx.canWriteCodeUnitCached
}

// compared in the database like the other reservation checks, so case-insensitive collations reserve case variants everywhere
func (ctx *preReceiveContext) isImmutableTagName(name string) (bool, error) {
	if ctx.hasImmutableTagsCached == nil {
		has, err := repo_model.HasImmutableTags(ctx, ctx.Repo.ID)
		if err != nil {
			return false, fmt.Errorf("Unable to get immutable tags: %v", err)
		}
		ctx.hasImmutableTagsCached = &has
	}
	if !*ctx.hasImmutableTagsCached {
		return false, nil
	}
	if err := repo_model.CheckTagMutable(ctx, ctx.Repo.ID, name); !errors.Is(err, repo_model.ErrImmutableTag) {
		return false, err
	}
	return true, nil
}

// checkNameNotReserved rejects creating a ref whose short name is reserved, since short refs like "@v1" resolve to it
func (ctx *preReceiveContext) checkNameNotReserved(name string, refFullName git.RefName) error {
	if reserved, err := ctx.isImmutableTagName(name); err != nil || !reserved {
		return err
	}
	return util.NewPermissionDeniedErrorf("Ref %s is reserved by an immutable release", refFullName)
}

// canWriteCodeRef returns true if pusher can write to the code ref (branch/tag/commit)
func (ctx *preReceiveContext) canWriteCodeRef(refFullName git.RefName) bool {
	if ctx.canWriteCodeUnit() {
		return true
	}
	// then check whether if the pusher is a maintainer who can write the PR author's head repo branch
	if !refFullName.IsBranch() {
		return false
	}
	return issues_model.CanMaintainerWriteToBranch(ctx, ctx.Permission, refFullName.BranchName(), ctx.Doer)
}

func (ctx *preReceiveContext) checkCanWriteRef(refFullName git.RefName) error {
	if !ctx.canWriteCodeRef(refFullName) {
		return util.NewPermissionDeniedErrorf("User permission denied for writing.")
	}
	return nil
}

// CheckCanCreatePullRequest checks whether the pusher may create a pull request by pushing to refs/for/
func CheckCanCreatePullRequest(doer *user_model.User, perm access_model.Permission, isWiki bool) error {
	canReadPullRequests := perm.CanRead(unit.TypePullRequests)
	if !canReadPullRequests || isWiki {
		return util.NewPermissionDeniedErrorf("%s", util.Iif(canReadPullRequests, "Pull requests are not supported on the wiki.", "User permission denied for creating pull-request."))
	}
	// a push updates the pusher's pull request of the same topic, but system users are shared, so they need write access
	if doer.ID <= 0 && !perm.CanWrite(unit.TypePullRequests) && !perm.CanWrite(unit.TypeCode) {
		return util.NewPermissionDeniedErrorf("User permission denied for writing to pull-request.")
	}
	return nil
}

// PreReceive checks whether the pushed refs are acceptable
func PreReceive(ctx context.Context, opts *ReceiveOptions) error {
	ourCtx := &preReceiveContext{
		Context:        ctx,
		ReceiveOptions: opts,
		env:            generateGitEnv(&opts.HookOptions), // Generate git environment for checking commits
	}

	// Iterate across the provided old commit IDs
	for i := range opts.OldCommitIDs {
		oldCommitID := opts.OldCommitIDs[i]
		newCommitID := opts.NewCommitIDs[i]
		refFullName := opts.RefFullNames[i]

		var err error
		switch {
		case refFullName.IsBranch():
			err = preReceiveBranch(ourCtx, oldCommitID, newCommitID, refFullName)
		case refFullName.IsTag():
			err = preReceiveTag(ourCtx, refFullName, git.IsEmptyObjectID(newCommitID))
		case refFullName.IsFor():
			err = preReceiveFor(ourCtx, refFullName)
		default:
			err = ourCtx.checkCanWriteRef(refFullName)
			if err == nil && !git.IsEmptyObjectID(newCommitID) {
				err = ourCtx.checkNameNotReserved(strings.TrimPrefix(refFullName.String(), "refs/"), refFullName)
				if err == nil && refFullName.IsRemote() {
					err = ourCtx.checkNameNotReserved(strings.TrimSuffix(refFullName.RemoteName(), "/HEAD"), refFullName) // short names also resolve to refs/remotes/<name>[/HEAD]
				}
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func preReceiveBranch(ctx *preReceiveContext, oldCommitID, newCommitID string, refFullName git.RefName) error {
	branchName := refFullName.BranchName()

	if err := ctx.checkCanWriteRef(refFullName); err != nil {
		return err
	}

	repo := ctx.Repo
	gitRepo := ctx.GitRepo
	emptyID := git.ObjectFormatFromName(ctx.Repo.ObjectFormatName).EmptyObjectID().String()
	isDeletingBranch := newCommitID == emptyID
	isUpdate := oldCommitID != emptyID
	if !ctx.IsWiki {
		if owned, err := pull_model.IsMergeQueueRef(ctx, repo.ID, refFullName); err != nil {
			return fmt.Errorf("Unable to check merge queue ref: %v", err)
		} else if owned {
			return util.NewPermissionDeniedErrorf("Branch %s is reserved for the merge queue", branchName)
		}
		if isUpdate && ctx.PullRequestID == 0 {
			if err := issues_model.CheckBranchNotQueuedForMerge(ctx, repo.ID, branchName); err != nil {
				return err
			}
		}
		if !isUpdate && !isDeletingBranch {
			if err := ctx.checkNameNotReserved(branchName, refFullName); err != nil {
				return err
			}
		}
	}

	defaultBranch := repo.DefaultBranch
	if ctx.IsWiki && repo.DefaultWikiBranch != "" {
		defaultBranch = repo.DefaultWikiBranch
	}

	if isDeletingBranch && branchName == defaultBranch {
		return util.NewPermissionDeniedErrorf("Branch %s is the default branch and cannot be deleted", branchName)
	}
	if isDeletingBranch && branchName == repo.GetPullRequestTargetBranch(ctx) {
		return util.NewPermissionDeniedErrorf("Branch %s is protected from deletion", branchName)
	}

	protectBranch, err := git_model.GetFirstMatchProtectedBranchRule(ctx, repo.ID, branchName)
	if err != nil {
		return fmt.Errorf("Unable to get protected branch: %v", err)
	}

	// Allow pushes to non-protected branches
	if protectBranch == nil {
		return nil
	}
	protectBranch.Repo = repo

	// This ref is a protected branch.
	//
	// First of all we need to enforce absolutely:
	//
	// 1. Enforce branch deletion permissions
	if isDeletingBranch {
		if !protectBranch.CanUserDelete(ctx, ctx.Doer, ctx.Permission) {
			return util.NewPermissionDeniedErrorf("Branch %s is protected from deletion", branchName)
		}
		return nil
	}

	requiresMergeQueue := isUpdate && !ctx.IsWiki && protectBranch.RequireMergeQueue
	if requiresMergeQueue && ctx.PullRequestID == 0 && !git_model.CanBypassBranchProtection(ctx, protectBranch, ctx.Doer, ctx.Permission.IsAdmin()) {
		return util.NewPermissionDeniedErrorf("Changes must be made through the merge queue for branch %s", branchName)
	}

	// 2. Disallow force pushes to protected branches
	isForcePush, err := checkForcePush(ctx, protectBranch, branchName, oldCommitID, newCommitID)
	if err != nil {
		return err
	}

	// 3. Enforce require signed commits and linear history
	if err := checkSignedCommits(ctx, protectBranch, branchName, oldCommitID, newCommitID); err != nil {
		return err
	}
	if err := checkLinearHistory(ctx, protectBranch, branchName, oldCommitID, newCommitID); err != nil {
		return err
	}

	// Now there are several tests which can be overridden:
	//
	// 4. Check protected file patterns - this is overridable from the UI
	changedProtectedFiles, protectedFilePath, err := checkProtectedFiles(ctx, protectBranch, branchName, oldCommitID, newCommitID)
	if err != nil {
		return err
	}

	// 5. Check if the doer is allowed to push (and force-push if the incoming push is a force-push)
	var canPush bool
	if isForcePush {
		canPush = !changedProtectedFiles && protectBranch.CanUserForcePush(ctx, ctx.Doer, ctx.Permission)
	} else {
		canPush = !changedProtectedFiles && protectBranch.CanUserPush(ctx, ctx.Doer, ctx.Permission)
	}

	// 6. If we're not allowed to push directly
	if !canPush || (requiresMergeQueue && ctx.PullRequestID != 0) {
		// Is this is a merge from the UI/API?
		if ctx.PullRequestID == 0 {
			// 6a. If we're not merging from the UI/API then there are two ways we got here:
			//
			// We are changing a protected file, and we're not allowed to do that
			if changedProtectedFiles {
				return util.NewPermissionDeniedErrorf("Branch %s is protected from changing file %s", branchName, protectedFilePath)
			}

			if isForcePush {
				return util.NewPermissionDeniedErrorf("Not allowed to force-push to protected branch %s", branchName)
			}

			// Allow commits that only touch unprotected files
			globs := protectBranch.GetUnprotectedFilePatterns()
			if len(globs) > 0 {
				unprotectedFilesOnly, err := pull_service.CheckUnprotectedFiles(ctx, gitRepo, branchName, oldCommitID, newCommitID, globs, ctx.env)
				if err != nil {
					return fmt.Errorf("Unable to check file protection for commits from %s to %s: %w", oldCommitID, newCommitID, err)
				}
				if unprotectedFilesOnly {
					// Commit only touches unprotected files, this is allowed
					return nil
				}
			}

			// Or we're simply not able to push to this protected branch
			return util.NewPermissionDeniedErrorf("Not allowed to push to protected branch %s", branchName)
		}
		// 6b. Merge (from UI or API)

		// Get the PR, user and permissions for the user in the repository
		pr, err := issues_model.GetPullRequestByID(ctx, ctx.PullRequestID)
		if err != nil {
			return fmt.Errorf("Unable to get PullRequest %d Error: %v", ctx.PullRequestID, err)
		}

		// Now check if the user is allowed to merge PRs for this repository
		// Note: we can use ctx.perm and ctx.user directly as they will have been loaded above
		allowedMerge, err := pull_service.IsUserAllowedToMerge(ctx, pr, ctx.Permission, ctx.Doer)
		if err != nil {
			return fmt.Errorf("Error calculating if allowed to merge: %v", err)
		}

		if !allowedMerge {
			return util.NewPermissionDeniedErrorf("Not allowed to push to protected branch %s", branchName)
		}

		// If we can bypass branch protection we can ignore status checks, reviews and protected files
		if git_model.CanBypassBranchProtection(ctx, protectBranch, ctx.Doer, ctx.Permission.IsAdmin()) {
			return nil
		}

		// Now if we're not an admin - we can't overwrite protected files so fail now
		if changedProtectedFiles {
			return util.NewPermissionDeniedErrorf("Branch %s is protected from changing file %s", branchName, protectedFilePath)
		}

		if protectBranch.RequireMergeQueue {
			entry, err := pull_model.GetMergeQueueEntryByPullID(ctx, pr.ID)
			if err != nil {
				return fmt.Errorf("Unable to get merge queue entry of pull request %d: %v", pr.ID, err)
			}
			if entry == nil || entry.BaseBranch != branchName || entry.GroupHeadSHA != newCommitID || entry.State != pull_model.MergeQueueStateMergeable {
				return util.NewPermissionDeniedErrorf("Branch %s requires pull requests to be merged through the merge queue", branchName)
			}
			return nil
		}

		// Check all status checks and reviews are ok
		if err := pull_service.CheckPullBranchProtections(ctx, pr, true); err != nil {
			if errors.Is(err, pull_service.ErrNotReadyToMerge) {
				return util.NewPermissionDeniedErrorf("Not allowed to push to protected branch %s and pr #%d is not ready to be merged: %s", branchName, ctx.PullRequestID, err.Error())
			}
			return fmt.Errorf("Unable to get status of pull request %d: %v", ctx.PullRequestID, err)
		}
	}
	return nil
}

// checkProtectedFiles reports whether the push changes a file that matches the
// branch's protected file patterns, and the first such path. It does not reject
// the push for that, since step 6 decides.
func checkProtectedFiles(ctx *preReceiveContext, protectBranch *git_model.ProtectedBranch, branchName, oldCommitID, newCommitID string) (changed bool, path string, _ error) {
	globs := protectBranch.GetProtectedFilePatterns()
	if len(globs) == 0 {
		return false, "", nil
	}

	_, err := pull_service.CheckFileProtection(ctx, ctx.GitRepo, branchName, oldCommitID, newCommitID, globs, 1, ctx.env)
	if err == nil {
		return false, "", nil
	}
	errFilePathProtected, isProtected := errors.AsType[pull_service.ErrFilePathProtected](err)
	if !isProtected {
		return false, "", fmt.Errorf("Unable to check file protection for commits from %s to %s: %w", oldCommitID, newCommitID, err)
	}
	return true, errFilePathProtected.Path, nil
}

// checkForcePush reports whether the push rewrites the branch history. It
// rejects the push when the branch does not allow force pushes.
func checkForcePush(ctx *preReceiveContext, protectBranch *git_model.ProtectedBranch, branchName, oldCommitID, newCommitID string) (isForcePush bool, _ error) {
	// A new branch has no history to rewrite.
	if oldCommitID == git.ObjectFormatFromName(ctx.Repo.ObjectFormatName).EmptyObjectID().String() {
		return false, nil
	}

	repo := ctx.Repo
	output, _, err := gitcmd.NewCommand("rev-list", "--max-count=1").
		AddDynamicArguments(oldCommitID, "^"+newCommitID).
		WithEnv(ctx.env).WithRepo(repo).RunStdString(ctx)
	if err != nil {
		return false, fmt.Errorf("Unable to detect force push between %s and %s in %s: %v", oldCommitID, newCommitID, repo.FullName(), err)
	}
	if len(output) == 0 {
		return false, nil
	}
	if !protectBranch.CanForcePush {
		return false, util.NewPermissionDeniedErrorf("Branch %s is protected from force push", branchName)
	}
	return true, nil
}

// checkSignedCommits rejects the push when the branch requires signed commits
// and a new commit is not verified.
func checkSignedCommits(ctx *preReceiveContext, protectBranch *git_model.ProtectedBranch, branchName, oldCommitID, newCommitID string) error {
	if !protectBranch.RequireSignedCommits {
		return nil
	}
	err := verifyCommits(ctx, oldCommitID, newCommitID, ctx.GitRepo, ctx.env)
	if err != nil {
		errUnverified, ok := errors.AsType[*errUnverifiedCommit](err)
		if !ok {
			return fmt.Errorf("Unable to check commits from %s to %s: %v", oldCommitID, newCommitID, err)
		}
		return util.NewPermissionDeniedErrorf("Branch %s is protected from unverified commit %s", branchName, errUnverified.sha)
	}
	return nil
}

// checkLinearHistory rejects the push when the branch requires linear history
// and a new commit is a merge commit.
func checkLinearHistory(ctx *preReceiveContext, protectBranch *git_model.ProtectedBranch, branchName, oldCommitID, newCommitID string) error {
	if !protectBranch.RequiredLinearHistory {
		return nil
	}
	mergeCommitID, err := git.FindMergeCommit(ctx, ctx.Repo, oldCommitID, newCommitID, ctx.env)
	if err != nil {
		return fmt.Errorf("Unable to check for merge commits from %s to %s: %v", oldCommitID, newCommitID, err)
	}
	if mergeCommitID != "" {
		return util.NewPermissionDeniedErrorf("Branch %s requires linear history and cannot contain merge commit %s", branchName, mergeCommitID)
	}
	return nil
}

func preReceiveTag(ctx *preReceiveContext, refFullName git.RefName, isDelete bool) error {
	if err := ctx.checkCanWriteRef(refFullName); err != nil {
		return err
	}

	tagName := refFullName.TagName()

	// reserved names cannot be created or moved, deleting is allowed once the release is gone
	immutable, err := ctx.isImmutableTagName(tagName)
	if err != nil {
		return err
	}
	if immutable && isDelete {
		if immutable, err = repo_model.IsImmutableReleaseTag(ctx, ctx.Repo.ID, tagName); err != nil {
			return fmt.Errorf("Unable to check immutable release %s: %v", tagName, err)
		}
	}
	if immutable {
		return util.NewPermissionDeniedErrorf("Tag %s is immutable", tagName)
	}

	if ctx.protectedTags == nil {
		ctx.protectedTags, err = git_model.GetProtectedTags(ctx, ctx.Repo.ID)
		if err != nil {
			return fmt.Errorf("Unable to get protected tags: %v", err)
		}
		ctx.protectedTags = util.SliceNilAsEmpty(ctx.protectedTags)
	}

	isAllowed, err := git_model.IsUserAllowedToControlTag(ctx, ctx.protectedTags, tagName, ctx.Doer.ID)
	if err != nil {
		return fmt.Errorf("unable to check allowed tags: %v", err)
	}
	if !isAllowed {
		return util.NewPermissionDeniedErrorf("Tag %s is protected", tagName)
	}
	return nil
}

func preReceiveFor(ctx *preReceiveContext, refFullName git.RefName) error {
	if err := CheckCanCreatePullRequest(ctx.Doer, ctx.Permission, ctx.IsWiki); err != nil {
		return err
	} else if ctx.Repo.IsEmpty {
		return util.NewPermissionDeniedErrorf("Can't create pull request for an empty repository.")
	} else if _, _, err := agit.GetAgitBranchInfo(ctx, ctx.Repo.ID, refFullName.ForBranchName()); err != nil {
		if errors.Is(err, util.ErrNotExist) {
			return util.NewPermissionDeniedErrorf("Unexpected ref: %s", refFullName)
		}
		return fmt.Errorf("Unable to get branch info for ref %s: %v", refFullName, err)
	}
	return nil
}

func generateGitEnv(opts *private.HookOptions) (env []string) {
	env = os.Environ()
	if opts.GitAlternativeObjectDirectories != "" {
		env = append(env, private.GitAlternativeObjectDirectories+"="+opts.GitAlternativeObjectDirectories)
	}
	if opts.GitObjectDirectory != "" {
		env = append(env, private.GitObjectDirectory+"="+opts.GitObjectDirectory)
	}
	if opts.GitQuarantinePath != "" {
		env = append(env, private.GitQuarantinePath+"="+opts.GitQuarantinePath)
	}
	return env
}
