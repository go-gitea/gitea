// Copyright 2021 Gitea. All rights reserved.
// SPDX-License-Identifier: MIT

package automerge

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
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/log"
	"gitea.dev/modules/process"
	"gitea.dev/modules/queue"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/services/automergequeue"
	"gitea.dev/services/mergequeue"
	notify_service "gitea.dev/services/notify"
	pull_service "gitea.dev/services/pull"
	repo_service "gitea.dev/services/repository"
)

// Init runs the task queue to that handles auto merges
func Init(ctx context.Context) error {
	notify_service.RegisterNotifier(NewNotifier())

	automergequeue.AutoMergeQueue = queue.CreateUniqueQueue(graceful.GetManager().ShutdownContext(), "pr_auto_merge",
		func(items ...automergequeue.AutoMergeItem) (unhandled []automergequeue.AutoMergeItem) {
			for _, item := range items {
				handleAutoMergeItem(item)
			}
			return nil
		},
	)
	if automergequeue.AutoMergeQueue == nil {
		return errors.New("unable to create pr_auto_merge queue")
	}
	go graceful.GetManager().RunWithCancel(automergequeue.AutoMergeQueue)
	populateRecentAutoMergeItems(ctx)
	return nil
}

func populateRecentAutoMergeItems(ctx context.Context) {
	// in case Gitea's restart aborted some scheduled auto-merge pull requests, try to re-start the recent ones
	pullIDs, err := pull_model.GetScheduledMergePullIDsSince(ctx, timeutil.TimeStampNow().AddDuration(-24*time.Hour))
	if err != nil {
		log.Error("Failed to get recent scheduled auto-merge pull requests: %v", err)
		return
	}
	for _, pullID := range pullIDs {
		pull, err := issues_model.GetPullRequestByID(ctx, pullID)
		if err != nil {
			log.Error("Failed to get scheduled pull request [%d]: %v", pullID, err)
			continue
		}
		automergequeue.StartAutoMergeCheckByPullHead(ctx, pull)
	}
}

func ScheduleAutoMerge(ctx context.Context, doer *user_model.User, pull *issues_model.PullRequest, style repo_model.MergeStyle, expectedHeadCommitID, message string, deleteBranchAfterMerge bool) error {
	if expectedHeadCommitID != "" {
		if _, err := pull_service.ResolveHeadCommitID(ctx, pull, expectedHeadCommitID); err != nil {
			return err
		}
	}

	err := db.WithTx(ctx, func(ctx context.Context) error {
		if err := pull_model.ScheduleAutoMerge(ctx, doer, pull.ID, style, message, deleteBranchAfterMerge); err != nil {
			return err
		}
		_, err := issues_model.CreatePullRequestComment(ctx, issues_model.CommentTypePRScheduledToAutoMerge, pull, doer, string(style))
		return err
	})
	if err == nil {
		log.Trace("Pull request [%d] scheduled for auto merge with style [%s] and message [%s]", pull.ID, style, message)
		pull_service.StartPullRequestCheckOnView(ctx, pull)
		automergequeue.StartAutoMergeCheckByPullHead(ctx, pull)
	}
	return err
}

var ErrAutoMergeNotScheduled = util.NewNotExistErrorf("auto merge is not scheduled")

func CancelScheduledAutoMerge(ctx context.Context, doer *user_model.User, pull *issues_model.PullRequest, perm access_model.Permission) error {
	exist, autoMerge, err := pull_model.GetScheduledMergeByPullID(ctx, pull.ID)
	if err != nil {
		return err
	} else if !exist {
		return ErrAutoMergeNotScheduled
	}
	if err := pull.LoadIssue(ctx); err != nil {
		return err
	}
	if !perm.CanActAsAuthorOf(doer, autoMerge.DoerID, pull.Issue.IsPull) && !pull.Issue.CanActAsPoster(doer, perm) {
		if allowed, err := pull_service.IsUserAllowedToMerge(ctx, pull, perm, doer); err != nil {
			return err
		} else if !allowed {
			return util.NewPermissionDeniedErrorf("user has no permission to cancel the scheduled auto merge")
		}
	}
	return pull_service.RemoveScheduledAutoMerge(ctx, doer, pull, "")
}

func disableAutoMergeIfHookRejected(ctx context.Context, pr *issues_model.PullRequest, autoMerge *pull_model.AutoMerge, perm *access_model.Permission, headCommitID string, mergeErr error) error {
	message, declined := pull_service.HookDeclinedMessage(mergeErr)
	if !declined {
		return nil
	}
	if currentHeadCommitID, err := git.GetFullCommitID(ctx, pr.BaseRepo, pr.GetGitHeadRefName()); err != nil || currentHeadCommitID != headCommitID {
		return err
	}
	if pull_service.CheckPullMergeable(ctx, autoMerge.Doer, perm, pr, pull_service.MergeCheckTypeGeneral, autoMerge.MergeStyle, false) != nil {
		return nil // Gitea's own protection check declined it, retry
	}
	return db.WithTx(ctx, func(ctx context.Context) error {
		if deleted, err := db.DeleteByID[pull_model.AutoMerge](ctx, autoMerge.ID); err != nil || deleted == 0 {
			return err
		}
		_, err := issues_model.CreateComment(ctx, &issues_model.CreateCommentOptions{
			Type:                issues_model.CommentTypePRUnScheduledToAutoMerge,
			Doer:                autoMerge.Doer,
			Repo:                pr.BaseRepo,
			Issue:               pr.Issue,
			Content:             "push_rejected",
			MergeFailureMessage: message,
		})
		return err
	})
}

var errSkipAutoMerge = errors.New("skip auto merge")

func handleAutoMergeItem(item automergequeue.AutoMergeItem) {
	ctx, _, finished := process.GetManager().AddContext(graceful.GetManager().HammerContext(), "AutoMerge: "+string(item))
	defer finished()

	fields := strings.Split(string(item), ":")
	if len(fields) != 3 || fields[0] != "pr" {
		return
	}
	pullIDStr, headCommitID := fields[1], fields[2]
	pullID, _ := strconv.ParseInt(pullIDStr, 10, 64)
	pr, err := issues_model.GetPullRequestByID(ctx, pullID)
	if err != nil {
		log.Error("AutoMerge: GetPullRequestByID[%d]: %v", pullID, err)
		return
	}

	err = handlePullRequestAutoMerge(ctx, pr, headCommitID)
	if errors.Is(err, errSkipAutoMerge) {
		log.Debug("AutoMerge: skipping pull request [%d] auto merge: %v", pullID, err)
	} else if err != nil {
		log.Error("AutoMerge: failed to auto merge pull request [%d]: %v", pullID, err)
	} else {
		log.Info("AutoMerge: auto merge pull request [%d]", pullID)
	}
}

// handlePullRequestAutoMerge merge the pull request if all checks are successful
func handlePullRequestAutoMerge(ctx context.Context, pr *issues_model.PullRequest, expectedHeadCommitID string) error {
	_ = pr.LoadIssue(ctx)
	if (pr.Issue != nil && pr.Issue.IsClosed) || pr.HasMerged {
		// if the PR has been closed or merged, delete the automerge record and skip
		_, err := pull_model.DeleteScheduledAutoMerge(ctx, pr.ID)
		if err != nil {
			return errors.Join(errSkipAutoMerge, err)
		}
		return nil
	}

	if !pr.IsStatusMergeable() || pr.IsWorkInProgress(ctx) {
		// quick check: if the PR can't be merged, just skip
		return errors.Join(errSkipAutoMerge, errors.New("pull request is not mergeable or is work in progress"))
	}

	// Check if there is a scheduled pr in the db
	exists, scheduledPRM, err := pull_model.GetScheduledMergeByPullID(ctx, pr.ID)
	if err != nil {
		return fmt.Errorf("failed to get scheduled auto-merge: %w", err)
	}
	if !exists {
		return errors.Join(errSkipAutoMerge, errors.New("pull request doesn't exist"))
	}

	if err = pr.LoadBaseRepo(ctx); err != nil {
		return fmt.Errorf("failed to load base repo: %w", err)
	}
	if err = pr.LoadHeadRepo(ctx); err != nil {
		return fmt.Errorf("failed to load head repo: %w", err)
	}

	// check the sha is the same as pull request head commit id
	baseGitRepo, err := git.OpenRepository(ctx, pr.BaseRepo)
	if err != nil {
		return fmt.Errorf("failed to open base git repo: %w", err)
	}
	defer baseGitRepo.Close()

	headCommitID, err := baseGitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
	if err != nil {
		return fmt.Errorf("failed to get ref commit ID: %w", err)
	}
	if headCommitID != expectedHeadCommitID {
		return errors.Join(errSkipAutoMerge, errors.New("head commit ID changed"))
	}

	// Get all checks for this pr
	// We get the latest sha commit hash again to handle the case where the check of a previous push
	// did not succeed or was not finished yet.

	switch pr.Flow {
	case issues_model.PullRequestFlowGithub:
		headBranchExist := pr.HeadRepo != nil
		if headBranchExist {
			headBranchExist, _ = git_model.IsBranchExist(ctx, pr.HeadRepo.ID, pr.HeadBranch)
		}
		if !headBranchExist {
			return errors.Join(errSkipAutoMerge, errors.New("head branch does not exist"))
		}
	case issues_model.PullRequestFlowAGit:
		headBranchExist := git.IsReferenceExist(ctx, pr.BaseRepo, pr.GetGitHeadRefName())
		if !headBranchExist {
			return errors.Join(errSkipAutoMerge, errors.New("head branch (agit) does not exist"))
		}
	default:
		return errors.Join(errSkipAutoMerge, errors.New("unsupported pull request git flow type"))
	}

	// Check if all checks succeeded
	pass, err := pull_service.IsPullCommitStatusPass(ctx, pr)
	if err != nil {
		return fmt.Errorf("failed to check pull commit status: %w", err)
	}
	if !pass {
		return errors.Join(errSkipAutoMerge, errors.New("unsuccessful status checks"))
	}

	// Merge if all checks succeeded
	_, doer, err := user_model.GetPossibleUserByID(ctx, scheduledPRM.DoerID)
	if err != nil {
		return fmt.Errorf("failed to get scheduled user[%d]: %w", scheduledPRM.DoerID, err)
	}

	perm, err := access_model.GetDoerRepoPermission(ctx, pr.BaseRepo, doer)
	if err != nil {
		return fmt.Errorf("failed to get doer repo permission: %w", err)
	}

	if err := pull_service.CheckPullMergeable(ctx, doer, &perm, pr, pull_service.MergeCheckTypeGeneral, scheduledPRM.MergeStyle, false); err != nil {
		return errors.Join(errSkipAutoMerge, errors.New("pull request is not mergeable"))
	}

	if queued, err := mergequeue.EnqueueIfRequired(ctx, doer, pr, expectedHeadCommitID, false, scheduledPRM.DeleteBranchAfterMerge); pull_service.IsErrSHADoesNotMatch(err) {
		return errors.Join(errSkipAutoMerge, err)
	} else if err != nil {
		return fmt.Errorf("failed to add PR:%d to the merge queue: %w", pr.ID, err)
	} else if queued {
		_, err := pull_model.DeleteScheduledAutoMerge(ctx, pr.ID)
		return err
	}

	// although expectedHeadCommitID is checked before, we should pass it to the Merge function to
	// make it be checked again in case the head commit id changed after the previous check.
	if err := pull_service.Merge(ctx, pr.ID, doer, scheduledPRM.MergeStyle, expectedHeadCommitID, scheduledPRM.Message, true); err != nil {
		if pull_service.IsErrSHADoesNotMatch(err) {
			return errors.Join(errSkipAutoMerge, err)
		}
		if disableErr := disableAutoMergeIfHookRejected(ctx, pr, scheduledPRM, &perm, expectedHeadCommitID, err); disableErr != nil {
			log.Error("disableAutoMergeIfHookRejected[%d]: %v", pr.ID, disableErr)
		}
		return fmt.Errorf("failed to merge PR:%d: %w", pr.ID, err)
	}

	// the PR has been merged, so no error should be returned after this point
	repo_service.DeleteBranchAfterMergeIfNeeded(ctx, doer, pr.BaseRepo, pr, &scheduledPRM.DeleteBranchAfterMerge)
	return nil
}
