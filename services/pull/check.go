// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/log"
	"gitea.dev/modules/process"
	"gitea.dev/modules/queue"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	asymkey_service "gitea.dev/services/asymkey"
	"gitea.dev/services/automergequeue"
)

// prPatchCheckerQueue represents a queue to handle update pull request tests
var prPatchCheckerQueue *queue.WorkerPoolQueue[string]

var (
	ErrIsClosed                  = errors.New("pull is closed")
	ErrNoPermissionToMerge       = errors.New("no permission to merge")
	ErrNotReadyToMerge           = errors.New("not ready to merge")
	ErrHasMerged                 = errors.New("has already been merged")
	ErrIsWorkInProgress          = errors.New("work in progress PRs cannot be merged")
	ErrNotMergeableState         = errors.New("not in mergeable state")
	ErrDependenciesLeft          = util.ErrorWrap(util.ErrUnprocessableContent, "is blocked by an open dependency")
	ErrHeadCommitsNotAllVerified = errors.New("the branch requires signed commits but not all head commits are verified")
	ErrLinearHistoryRequired     = util.ErrorWrapTranslatable(util.NewInvalidArgumentErrorf("the branch requires linear history"), "repo.pulls.required_linear_history")
)

func markPullRequestStatusAsChecking(ctx context.Context, pr *issues_model.PullRequest) bool {
	pr.Status = issues_model.PullRequestStatusChecking
	_, err := pr.UpdateColsIfNotMerged(ctx, "status")
	if err != nil {
		log.Error("UpdateColsIfNotMerged failed, pr: %-v, err: %v", pr, err)
		return false
	}
	pr, err = issues_model.GetPullRequestByID(ctx, pr.ID)
	if err != nil {
		log.Error("GetPullRequestByID failed, pr: %-v, err: %v", pr, err)
		return false
	}
	return pr.Status == issues_model.PullRequestStatusChecking
}

var AddPullRequestToCheckQueue = realAddPullRequestToCheckQueue

func realAddPullRequestToCheckQueue(prID int64) {
	err := prPatchCheckerQueue.Push(strconv.FormatInt(prID, 10))
	if err != nil && !errors.Is(err, queue.ErrAlreadyInQueue) {
		log.Error("Error adding %v to the pull requests check queue: %v", prID, err)
	}
}

func StartPullRequestCheckImmediately(ctx context.Context, pr *issues_model.PullRequest) {
	if !markPullRequestStatusAsChecking(ctx, pr) {
		return
	}
	AddPullRequestToCheckQueue(pr.ID)
}

// StartPullRequestCheckDelayable will delay the check if the pull request was not updated recently.
// When the "base" branch gets updated, all PRs targeting that "base" branch need to re-check whether
// they are mergeable.
// When there are too many stale PRs, each "base" branch update will consume a lot of system resources.
// So we can delay the checks for PRs that were not updated recently, only mark their status as
// "checking", and then next time when these PRs are updated or viewed, the real checks will run.
func StartPullRequestCheckDelayable(ctx context.Context, pr *issues_model.PullRequest) {
	if !markPullRequestStatusAsChecking(ctx, pr) {
		return
	}

	if setting.Repository.PullRequest.DelayCheckForInactiveDays >= 0 {
		if err := pr.LoadIssue(ctx); err != nil {
			return
		}
		duration := 24 * time.Hour * time.Duration(setting.Repository.PullRequest.DelayCheckForInactiveDays)
		if pr.Issue.UpdatedUnix.AddDuration(duration) <= timeutil.TimeStampNow() {
			return
		}
	}

	AddPullRequestToCheckQueue(pr.ID)
}

func StartPullRequestCheckOnView(ctx context.Context, pr *issues_model.PullRequest) {
	// TODO: its correctness totally depends on the "unique queue" feature and the global lock.
	// So duplicate "start" requests will be ignored if there is already a task in the queue or one is running.
	// Ideally in the future we should decouple the "unique queue" feature from the "start" request.
	if pr.Status == issues_model.PullRequestStatusChecking {
		if setting.IsInTesting {
			// In testing mode, there might be an "immediate" queue, which is not a real queue, everything is executed in the same goroutine
			// So we can't use the global lock here, otherwise it will cause a deadlock.
			AddPullRequestToCheckQueue(pr.ID)
		} else {
			// When a PR check starts, the task is popped from the queue and the task handler acquires the global lock
			// So we need to acquire the global lock here to prevent from duplicate tasks
			_, _ = globallock.TryLockAndDo(ctx, getPullWorkingLockKey(pr.ID), func(ctx context.Context) error {
				AddPullRequestToCheckQueue(pr.ID) // the queue is a unique queue and won't add the same task again
				return nil
			})
		}
	}
}

type MergeCheckType int

const (
	MergeCheckTypeGeneral  MergeCheckType = iota // general merge checks for "merge", "rebase", "squash", etc
	MergeCheckTypeManually                       // Manually Merged button (mark a PR as merged manually)
	MergeCheckTypeAuto                           // Auto Merge (Scheduled Merge) After Checks Succeed
)

func MergeableState(ctx context.Context, pr *issues_model.PullRequest) string {
	if err := pr.LoadIssue(ctx); err != nil {
		log.Error("MergeableState: LoadIssue: %v", err)
		return "unknown"
	}
	switch {
	case pr.Issue.IsClosed || pr.IsChecking() || pr.Status == issues_model.PullRequestStatusError:
		return "unknown"
	case pr.IsFilesConflicted() || pr.IsUnrelated():
		return "dirty"
	case pr.IsWorkInProgress(ctx) || !pr.IsStatusMergeable():
		return "blocked"
	}
	err := CheckPullBranchProtections(ctx, pr, false)
	if errors.Is(err, ErrNotReadyToMerge) {
		return "blocked"
	}
	if err != nil {
		log.Error("MergeableState: CheckPullBranchProtections: %v", err)
		return "unknown"
	}
	return "clean"
}

// CheckPullMergeable check if the pull mergeable based on all conditions (branch protection, merge options, ...)
// mergeStyle tailors the "require signed commits" prechecks:
//   - fast-forward-only: no Gitea commit is produced, so Gitea's merge-signing check is skipped;
//     only the user's head commits are verified.
//   - merge: both the head commits must be verified and Gitea must sign the merge commit.
//   - rebase, rebase-merge, squash: Gitea rewrites the commits and signs each, so only Gitea's
//     signing ability is checked.
func CheckPullMergeable(stdCtx context.Context, doer *user_model.User, perm *access_model.Permission, pr *issues_model.PullRequest, mergeCheckType MergeCheckType, mergeStyle repo_model.MergeStyle, forceMerge bool) error {
	return db.WithTx(stdCtx, func(ctx context.Context) error {
		if pr.HasMerged {
			return ErrHasMerged
		}

		if err := pr.LoadIssue(ctx); err != nil {
			log.Error("Unable to load issue[%d] for %-v: %v", pr.IssueID, pr, err)
			return err
		} else if pr.Issue.IsClosed {
			return ErrIsClosed
		}

		if allowedMerge, err := IsUserAllowedToMerge(ctx, pr, *perm, doer); err != nil {
			log.Error("Error whilst checking if %-v is allowed to merge %-v: %v", doer, pr, err)
			return err
		} else if !allowedMerge {
			return ErrNoPermissionToMerge
		}

		if mergeCheckType == MergeCheckTypeManually {
			// if doer is doing "manually merge" (mark as merged manually), do not check anything
			return nil
		}

		if pr.IsWorkInProgress(ctx) {
			return ErrIsWorkInProgress
		}

		if !pr.IsStatusMergeable() && (mergeCheckType != MergeCheckTypeAuto || !pr.IsFilesConflicted() && !pr.IsChecking()) { // auto merge waits out conflicts and checking
			return ErrNotMergeableState
		}

		pb, err := git_model.GetFirstMatchProtectedBranchRule(ctx, pr.BaseRepoID, pr.BaseBranch)
		if err != nil {
			return err
		}

		if errProtection := CheckPullBranchProtections(ctx, pr, false); errProtection != nil {
			if !errors.Is(errProtection, ErrNotReadyToMerge) {
				log.Error("Error whilst checking pull branch protection for %-v: %v", pr, errProtection)
				return errProtection
			}

			// Now the branch protection check failed, check whether the failure could be skipped (skip by setting err = nil)

			// * when doing Auto Merge (Scheduled Merge After Checks Succeed), skip the branch protection check
			if mergeCheckType == MergeCheckTypeAuto {
				errProtection = nil
			}

			// * if the doer tries to "Force Merge", check whether it is really allowed
			if forceMerge {
				isRepoAdmin := access_model.IsUserRepoAdmin(ctx, pr.BaseRepo, doer)
				canForceMerge := isRepoAdmin
				if pb != nil {
					canForceMerge = git_model.CanBypassBranchProtection(ctx, pb, doer, isRepoAdmin)
				}
				if canForceMerge {
					errProtection = nil
				}
			}

			// If there is still a branch protection check error, return it
			if errProtection != nil {
				return errProtection
			}
		}

		if MergesThroughQueue(ctx, pb, pr.BaseRepo, doer, forceMerge) {
			mergeStyle = pb.MergeQueue.MergeMethod
		} else if !pr.BaseRepo.MustGetUnit(ctx, unit.TypePullRequests).PullRequestsConfig().IsMergeStyleAllowed(mergeStyle) {
			return ErrInvalidMergeStyle{ID: pr.BaseRepoID, Style: mergeStyle}
		}

		if err := CheckLinearHistory(ctx, pr, pb, mergeStyle); err != nil {
			return err
		}

		if err := checkSigningRequirements(ctx, pr, pb, doer, mergeStyle); err != nil {
			return err
		}

		if noDeps, err := issues_model.IssueNoDependenciesLeft(ctx, pr.Issue); err != nil {
			return err
		} else if !noDeps {
			return ErrDependenciesLeft
		}

		return nil
	})
}

// CheckLinearHistory checks whether the merge style would add merge commits to a branch that requires linear history.
// Squash and rebase drop the merge commits of the head branch, fast-forward-only keeps them.
func CheckLinearHistory(ctx context.Context, pr *issues_model.PullRequest, pb *git_model.ProtectedBranch, mergeStyle repo_model.MergeStyle) error {
	if pb == nil || !pb.RequiredLinearHistory {
		return nil
	}
	if mergeStyle.CreatesMergeCommit() {
		return ErrLinearHistoryRequired
	}
	if mergeStyle == repo_model.MergeStyleFastForwardOnly {
		mergeCommitID, err := git.FindMergeCommit(ctx, pr.BaseRepo, git.BranchPrefix+pr.BaseBranch, pr.GetGitHeadRefName(), nil)
		if err != nil {
			return err
		} else if mergeCommitID != "" {
			return ErrLinearHistoryRequired
		}
	}
	return nil
}

// checkSigningRequirements enforces the target branch's RequireSignedCommits rule
// against the selected merge style:
//   - fast-forward-only and merge keep the user's commits on the base branch, so
//     those commits must all be verified, or the pre-receive hook will reject the
//     push with a generic error.
//   - fast-forward-only creates no Gitea commit, so Gitea's signing key is not used.
//   - merge, rebase, rebase-merge and squash produce a Gitea-signed commit, so
//     Gitea must be configured to sign it.
func checkSigningRequirements(ctx context.Context, pr *issues_model.PullRequest, pb *git_model.ProtectedBranch, doer *user_model.User, mergeStyle repo_model.MergeStyle) error {
	if pb == nil || !pb.RequireSignedCommits {
		return nil
	}

	gitRepo, err := git.OpenRepositoryFromContext(ctx, pr.BaseRepo)
	if err != nil {
		return err
	}
	defer gitRepo.Close()

	if mergeStyle == repo_model.MergeStyleFastForwardOnly || mergeStyle == repo_model.MergeStyleMerge {
		verified, err := asymkey_service.AllHeadCommitsVerified(ctx, pr, gitRepo)
		if err != nil {
			return err
		}
		if !verified {
			return ErrHeadCommitsNotAllVerified
		}
	}

	if mergeStyle != repo_model.MergeStyleFastForwardOnly {
		if _, _, _, err := asymkey_service.SignMerge(ctx, pr, doer, gitRepo, pr.BaseBranch, pr.GetGitHeadRefName()); err != nil {
			return err
		}
	}
	return nil
}

// markPullRequestAsMergeable checks if pull request is possible to leaving checking status,
// and set to be either conflict or mergeable.
func markPullRequestAsMergeable(ctx context.Context, pr *issues_model.PullRequest) error {
	// If the status has not been changed to conflict by the conflict checking functions then we are mergeable
	if pr.Status == issues_model.PullRequestStatusChecking {
		pr.Status = issues_model.PullRequestStatusMergeable
	}

	// Make sure there is no waiting test to process before leaving the checking status.
	has, err := prPatchCheckerQueue.Has(strconv.FormatInt(pr.ID, 10))
	if err != nil {
		log.Error("Unable to check if the queue is waiting to reprocess %-v. Error: %v", pr, err)
	}

	if has {
		log.Trace("Not updating status for %-v as it is due to be rechecked", pr)
		return nil
	}

	if _, err := pr.UpdateColsIfNotMerged(ctx, "merge_base", "status", "conflicted_files", "changed_protected_files"); err != nil {
		return err
	}

	automergequeue.StartAutoMergeCheckByPullHead(ctx, pr)
	return nil
}

// getMergeCommit checks if a pull request has been merged
// Returns the git.Commit of the pull request if merged
func getMergeCommit(ctx context.Context, pr *issues_model.PullRequest) (*git.Commit, error) {
	if err := pr.LoadBaseRepo(ctx); err != nil {
		return nil, fmt.Errorf("unable to load base repo for %s: %w", pr, err)
	}

	prHeadRef := pr.GetGitHeadRefName()

	// Check if the pull request is merged into BaseBranch
	cmd := gitcmd.NewCommand("merge-base", "--is-ancestor").AddDynamicArguments(prHeadRef, pr.BaseBranch)
	if err := cmd.WithRepo(pr.BaseRepo).RunWithStderr(ctx); err != nil {
		if gitcmd.IsErrorExitCode(err, 1) {
			return nil, util.ErrNotExist // prHeadRef is not an ancestor of the base branch, no merge commit is found
		}
		// Errors are signaled by a non-zero status that is not 1
		return nil, fmt.Errorf("%-v git merge-base --is-ancestor: %w", pr, err)
	}

	// If merge-base successfully exits then prHeadRef is an ancestor of pr.BaseBranch

	// Find the head commit id
	prHeadCommitID, err := git.GetFullCommitID(ctx, pr.BaseRepo, prHeadRef)
	if err != nil {
		return nil, fmt.Errorf("GetFullCommitID(%s) in %s: %w", prHeadRef, pr.BaseRepo.FullName(), err)
	}
	if prHeadCommitID == pr.MergeBase {
		return nil, util.ErrNotExist // empty PR, no merge commit is found
	}

	gitRepo, err := git.OpenRepository(ctx, pr.BaseRepo)
	if err != nil {
		return nil, fmt.Errorf("%-v OpenRepository: %w", pr.BaseRepo, err)
	}
	defer gitRepo.Close()

	objectFormat := git.ObjectFormatFromName(pr.BaseRepo.ObjectFormatName)

	// Get the commit from BaseBranch where the pull request got merged.
	// When several PRs targeting the same base are merged in a single push,
	// rev-list returns one line per merge commit on the ancestry path; we
	// only want the first one (the oldest, with --reverse, i.e. the merge
	// commit that actually introduced this PR).
	mergeCommit, _, err := gitcmd.NewCommand("rev-list", "--ancestry-path", "--merges", "--reverse").
		AddDynamicArguments(prHeadCommitID + ".." + pr.BaseBranch).WithRepo(pr.BaseRepo).RunStdString(ctx)
	if err != nil {
		return nil, fmt.Errorf("git rev-list --ancestry-path --merges --reverse: %w", err)
	}

	// only use the latest commit as merge commit if the output contains multiple commits
	mergeCommit = strings.TrimSpace(mergeCommit)
	mergeCommit, _, _ = strings.Cut(mergeCommit, "\n")
	if len(mergeCommit) < objectFormat.FullLength() {
		// PR was maybe fast-forwarded, so just use last commit of PR
		mergeCommit = prHeadCommitID
	}
	commit, err := gitRepo.GetCommit(ctx, mergeCommit)
	if err != nil {
		return nil, fmt.Errorf("GetMergeCommit[%s]: %w", mergeCommit, err)
	}

	return commit, nil
}

func getMergerForManuallyMergedPullRequest(ctx context.Context, pr *issues_model.PullRequest) (*user_model.User, error) {
	var errs []error
	if branch, err := git_model.GetBranchExisting(ctx, pr.BaseRepoID, pr.BaseBranch); err != nil {
		errs = append(errs, err)
	} else {
		err := branch.LoadPusher(ctx) // LoadPusher uses ghost for non-existing user
		if branch.Pusher != nil && branch.Pusher.ID > 0 {
			return branch.Pusher, nil
		} else if err != nil {
			errs = append(errs, err)
		}
	}

	// When the doer (pusher) is unknown set the BaseRepo owner as merger
	err := pr.BaseRepo.LoadOwner(ctx)
	if err == nil {
		return pr.BaseRepo.Owner, nil
	}
	errs = append(errs, err)
	return nil, fmt.Errorf("unable to find merger for manually merged pull request: %w", errors.Join(errs...))
}

// manuallyMergedByPushedCommit checks if a pull request got manually merged
// When a pull request got manually merged mark the pull request as merged
func manuallyMergedByPushedCommit(ctx context.Context, pr *issues_model.PullRequest) bool {
	if err := pr.LoadBaseRepo(ctx); err != nil {
		log.Error("%-v LoadBaseRepo: %v", pr, err)
		return false
	}

	if unit, err := pr.BaseRepo.GetUnit(ctx, unit.TypePullRequests); err == nil {
		config := unit.PullRequestsConfig()
		if !config.AutodetectManualMerge {
			return false
		}
	} else {
		log.Error("%-v BaseRepo.GetUnit(unit.TypePullRequests): %v", pr, err)
		return false
	}

	commit, err := getMergeCommit(ctx, pr)
	if errors.Is(err, util.ErrNotExist) {
		return false
	} else if err != nil {
		log.Error("%-v getMergeCommit: %v", pr, err)
		return false
	}

	merger, err := getMergerForManuallyMergedPullRequest(ctx, pr)
	if err != nil {
		log.Error("%-v getMergerForManuallyMergedPullRequest: %v", pr, err)
		return false
	}

	merged, err := MarkAsMerged(ctx, pr, commit.ID.String(), timeutil.TimeStamp(commit.Author.When.Unix()), merger, issues_model.PullRequestStatusManuallyMerged)
	if err != nil {
		log.Error("%-v MarkAsMerged : %v", pr, err)
	}
	return merged
}

// InitializePullRequests checks and tests untested patches of pull requests.
func InitializePullRequests(ctx context.Context) {
	prIdSet := container.Set[int64]{}

	prs, err := issues_model.GetInterruptedPullRequestIDs(ctx)
	if err != nil {
		log.Error("Failed to query interrupted PRs: %v", err)
	} else {
		prIdSet.AddMultiple(prs...)
	}

	// If we prefer to delay the checks, then no need to do PR check during startup, there should be not much difference
	if setting.Repository.PullRequest.DelayCheckForInactiveDays < 0 {
		prs, err := issues_model.GetPullRequestIDsByCheckStatus(ctx, issues_model.PullRequestStatusChecking)
		if err != nil {
			log.Error("Failed to query PRs that need checking: %v", err)
		} else {
			prIdSet.AddMultiple(prs...)
		}
	}

	for _, prID := range prIdSet.Values() {
		select {
		case <-ctx.Done():
			return
		default:
			AddPullRequestToCheckQueue(prID)
		}
	}
}

func restoreInterruptedMerge(ctx context.Context, pr *issues_model.PullRequest) (bool, error) {
	hasCommitBeenMerged, err := hasPullRequestCommitBeenMerged(ctx, pr)
	if err != nil {
		return false, err
	}
	if !hasCommitBeenMerged {
		return false, nil
	}
	return MarkAsMerged(ctx, pr, pr.MergedCommitID, pr.MergedUnix, pr.Merger, pr.Status)
}

func checkPullRequestMergeable(prID int64) {
	ctx := graceful.GetManager().HammerContext()

	ctx, _, finished := process.GetManager().AddContext(ctx, fmt.Sprintf("Test PR[%d] from patch checking queue", prID))
	defer finished()

	err := globallock.LockAndDo(ctx, getPullWorkingLockKey(prID), func(ctx context.Context) error {
		pr, err := issues_model.GetPullRequestByID(ctx, prID)
		if err != nil {
			return err
		}

		if pr.HasMerged {
			log.Trace("%-v is already merged (status: %s, merge commit: %s)", pr, pr.Status, pr.MergedCommitID)
			return nil
		}

		if ok, err := restoreInterruptedMerge(ctx, pr); err != nil {
			return err
		} else if ok {
			return nil
		}

		if manuallyMergedByPushedCommit(ctx, pr) {
			log.Trace("%-v is manually merged (status: %s, merge commit: %s)", pr, pr.Status, pr.MergedCommitID)
			return nil
		}

		if err := checkPullRequestBranchMergeable(ctx, pr); err != nil {
			log.Error("checkPullRequestBranchMergeable[%-v]: %v", pr, err)
			pr.Status = issues_model.PullRequestStatusError
			if err := pr.UpdateCols(ctx, "status"); err != nil {
				log.Error("update pr [%-v] status to PullRequestStatusError failed: %v", pr, err)
			}
			return err
		}

		return markPullRequestAsMergeable(ctx, pr)
	})
	if err != nil {
		log.Error("Unable to checkPullRequestMergeable[%d]: %v", prID, err)
	}
}

// CheckPRsForBaseBranch check all pulls with base branch
func CheckPRsForBaseBranch(ctx context.Context, baseRepo *repo_model.Repository, baseBranchName string) error {
	prs, err := issues_model.GetUnmergedPullRequestsByBaseInfo(ctx, baseRepo.ID, baseBranchName)
	if err != nil {
		return err
	}
	for _, pr := range prs {
		StartPullRequestCheckImmediately(ctx, pr)
	}
	return nil
}

// Init runs the task queue to test all the checking status pull requests
func Init() error {
	prPatchCheckerQueue = queue.CreateUniqueQueue(graceful.GetManager().ShutdownContext(), "pr_patch_checker", func(items ...string) []string {
		for _, s := range items {
			id, _ := strconv.ParseInt(s, 10, 64)
			checkPullRequestMergeable(id)
		}
		return nil
	})

	if prPatchCheckerQueue == nil {
		return errors.New("unable to create pr_patch_checker queue")
	}

	go graceful.GetManager().RunWithCancel(prPatchCheckerQueue)
	go graceful.GetManager().RunWithShutdownContext(InitializePullRequests)
	return nil
}
