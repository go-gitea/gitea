// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/base"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/htmlutil"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	git_service "gitea.dev/services/git"
	issue_service "gitea.dev/services/issue"
	notify_service "gitea.dev/services/notify"
	websocket_service "gitea.dev/services/websocket"

	"xorm.io/builder"
)

func getPullWorkingLockKey(prID int64) string {
	return fmt.Sprintf("pull_working_%d", prID)
}

// getPullReviewLockKey is for comparing reviews with the head, neither may change meanwhile.
// It can be taken while holding the working lock but not the other way round: updating a pull request
// holds the working lock while the push hook synchronizes the head.
func getPullReviewLockKey(prID int64) string {
	return fmt.Sprintf("pull_review_%d", prID)
}

type NewPullRequestOptions struct {
	Repo            *repo_model.Repository
	Issue           *issues_model.Issue
	LabelIDs        []int64
	AttachmentUUIDs []string
	PullRequest     *issues_model.PullRequest
	AssigneeIDs     []int64
	Reviewers       []*user_model.User
	TeamReviewers   []*organization.Team
	ProjectIDs      []int64
}

// NewPullRequest creates new pull request with labels for repository.
func NewPullRequest(ctx context.Context, basePerm access_model.Permission, opts *NewPullRequestOptions) error {
	repo, issue, labelIDs, uuids, pr, assigneeIDs := opts.Repo, opts.Issue, opts.LabelIDs, opts.AttachmentUUIDs, opts.PullRequest, opts.AssigneeIDs
	if err := issue.LoadPoster(ctx); err != nil {
		return err
	}
	issue.Repo = repo
	if err := issue_service.CheckReviewerTeams(ctx, issue, issue.Poster, opts.TeamReviewers...); err != nil {
		if issues_model.IsErrNotValidReviewRequest(err) {
			return util.ErrorWrap(util.ErrUnprocessableContent, "%s", err)
		}
		return err
	}

	if user_model.IsUserBlockedBy(ctx, issue.Poster, repo.OwnerID) {
		return util.ErrorWrapTranslatable(user_model.ErrBlockedUser, "repo.creation_blocked_by_owner")
	}
	if user_model.IsUserBlockedBy(ctx, issue.Poster, assigneeIDs...) {
		return util.ErrorWrapTranslatable(user_model.ErrBlockedUser, "repo.creation_blocked_by_assignee")
	}

	restriction := repo.MustGetUnit(ctx, unit.TypePullRequests).PullRequestsConfig().CreationRestriction
	err := issue_service.CheckCreationRestriction(basePerm, unit.TypePullRequests, restriction)
	if err != nil {
		return err
	}

	// User should be either a writer to the base repo (or agit flow), or a writer to the head repo.
	// Otherwise, a head repo reader should not create a pull request into a repo where they don't have write access.
	canCreateInBaseRepo := basePerm.CanWrite(unit.TypePullRequests) || pr.Flow == issues_model.PullRequestFlowAGit
	if !canCreateInBaseRepo {
		if err := pr.LoadHeadRepo(ctx); err != nil {
			return err
		}
		headPerm, err := access_model.GetDoerRepoPermission(ctx, pr.HeadRepo, issue.Poster)
		if err != nil {
			return err
		}
		if !headPerm.CanWrite(unit.TypeCode) {
			return issues_model.Errors().MustHeadRepoCodeWriter
		}
	}

	canAssignProject := basePerm.CanWrite(unit.TypePullRequests) || basePerm.CanWrite(unit.TypeProjects)

	if err := checkPullRequestBranchMergeable(ctx, pr); err != nil {
		return err
	}

	assigneeCommentMap := make(map[int64]*issues_model.Comment)
	assignees := make(map[int64]*user_model.User)
	var reviewNotifiers []*issue_service.ReviewRequestNotifier
	var addedProjectIDs []int64
	err = db.WithTx(ctx, func(ctx context.Context) error {
		err := issues_model.NewPullRequest(ctx, repo, issue, labelIDs, uuids, pr)
		if err != nil {
			return err
		}

		for _, assigneeID := range assigneeIDs {
			assignee, err := user_model.GetUserByID(ctx, assigneeID)
			if err != nil {
				log.Error("GetUserByID: %v", err)
				continue
			}
			comment, err := issue_service.AddAssigneeIfNotAssigned(ctx, issue, issue.Poster, assignee)
			if err != nil {
				return err
			}
			assignees[assigneeID] = assignee
			assigneeCommentMap[assigneeID] = comment
		}

		if len(opts.ProjectIDs) > 0 && canAssignProject {
			if addedProjectIDs, _, err = issues_model.IssueAssignOrRemoveProject(ctx, issue, issue.Poster, opts.ProjectIDs); err != nil {
				return err
			}
		}

		pr.Issue = issue
		issue.PullRequest = pr

		if pr.Flow == issues_model.PullRequestFlowGithub {
			if err = PushToBaseRepo(ctx, pr); err != nil {
				return err
			}
			if err = syncCommitDivergence(ctx, pr); err != nil {
				return err
			}
		} else { // agit
			if err = UpdateRefForAgit(ctx, pr); err != nil {
				return err
			}
		}

		// add first push codes comment
		if _, _, err := CreatePushPullComment(ctx, issue.Poster, pr, git.BranchPrefix+pr.BaseBranch, pr.GetGitHeadRefName(), false); err != nil {
			return err
		}

		if !pr.IsWorkInProgress(ctx) {
			reviewNotifiers, err = issue_service.PullRequestCodeOwnersReview(ctx, pr)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		// cleanup: this will only remove the reference, the real commit will be clean up when next GC
		if err1 := git.RemoveRef(ctx, pr.BaseRepo, pr.GetGitHeadRefName()); err1 != nil {
			log.Error("RemoveRef: %v", err1)
		}
		return err
	}
	if baseCommitID, err := git.GetFullCommitID(ctx, pr.BaseRepo, git.BranchPrefix+pr.BaseBranch); err != nil {
		log.Error("GetFullCommitID for %-v: %v", pr, err)
	} else if _, err := UpdateMergeRef(ctx, pr, baseCommitID, pr.HeadCommitID); err != nil {
		log.Error("UpdateMergeRef for %-v: %v", pr, err)
	}

	issue_service.ReviewRequestNotify(ctx, issue, issue.Poster, reviewNotifiers)

	// Request reviews, these should be requested before other notifications because they will add request reviews record
	// on database
	permDoer, err := access_model.GetDoerRepoPermission(ctx, repo, issue.Poster)
	if err != nil {
		return err
	}
	for _, reviewer := range opts.Reviewers {
		if _, err = issue_service.ReviewRequest(ctx, pr.Issue, issue.Poster, &permDoer, reviewer, true); err != nil {
			return err
		}
	}
	if _, err = issue_service.AddTeamReviewRequests(ctx, pr.Issue, issue.Poster, opts.TeamReviewers...); err != nil {
		return err
	}

	mentions, err := issues_model.FindAndUpdateIssueMentions(ctx, issue, issue.Poster, issue.Content)
	if err != nil {
		return err
	}
	notify_service.NewPullRequest(ctx, pr, mentions)
	if len(issue.Labels) > 0 {
		notify_service.IssueChangeLabels(ctx, issue.Poster, issue, issue.Labels, nil)
	}
	if issue.Milestone != nil {
		notify_service.IssueChangeMilestone(ctx, issue.Poster, issue, 0)
	}
	for _, assignee := range assignees {
		notify_service.IssueChangeAssignee(ctx, issue.Poster, issue, assignee, false, assigneeCommentMap[assignee.ID])
	}
	notify_service.IssueChangeProjects(ctx, issue.Poster, issue, addedProjectIDs, nil)

	return nil
}

// ErrPullRequestHasMerged represents a "PullRequestHasMerged"-error
type ErrPullRequestHasMerged struct {
	ID         int64
	IssueID    int64
	HeadRepoID int64
	BaseRepoID int64
	HeadBranch string
	BaseBranch string
}

// IsErrPullRequestHasMerged checks if an error is a ErrPullRequestHasMerged.
func IsErrPullRequestHasMerged(err error) bool {
	_, ok := err.(ErrPullRequestHasMerged)
	return ok
}

// Error does pretty-printing :D
func (err ErrPullRequestHasMerged) Error() string {
	return fmt.Sprintf("pull request has merged [id: %d, issue_id: %d, head_repo_id: %d, base_repo_id: %d, head_branch: %s, base_branch: %s]",
		err.ID, err.IssueID, err.HeadRepoID, err.BaseRepoID, err.HeadBranch, err.BaseBranch)
}

var ErrRetargetQueuedPull = util.ErrorWrapTranslatable(util.ErrUnprocessableContent, "repo.pulls.merge_queue.cannot_change_base")

// ChangeTargetBranch changes the target branch of this pull request, as the given user.
func ChangeTargetBranch(ctx context.Context, pr *issues_model.PullRequest, doer *user_model.User, targetBranch string) (err error) {
	releaser, err := globallock.Lock(ctx, getPullWorkingLockKey(pr.ID))
	if err != nil {
		log.Error("lock.Lock(): %v", err)
		return fmt.Errorf("lock.Lock: %w", err)
	}
	defer releaser()

	// Current target branch is already the same
	if pr.BaseBranch == targetBranch {
		return nil
	}

	if pr.Issue.IsClosed {
		return issues_model.ErrIssueIsClosed{
			ID:     pr.Issue.ID,
			RepoID: pr.Issue.RepoID,
			Index:  pr.Issue.Index,
			IsPull: true,
		}
	}

	if pr.HasMerged {
		return ErrPullRequestHasMerged{
			ID:         pr.ID,
			IssueID:    pr.Index,
			HeadRepoID: pr.HeadRepoID,
			BaseRepoID: pr.BaseRepoID,
			HeadBranch: pr.HeadBranch,
			BaseBranch: pr.BaseBranch,
		}
	}

	if entry, err := pull_model.GetMergeQueueEntryByPullID(ctx, pr.ID); err != nil {
		return err
	} else if entry != nil {
		if err := pr.LoadBaseRepo(ctx); err != nil {
			return err
		}
		if _, err := git.GetBranchCommitID(ctx, pr.BaseRepo, pr.BaseBranch); err == nil {
			return ErrRetargetQueuedPull
		} else if !git.IsErrNotExist(err) {
			return err
		}
	}

	exist, err := git_model.IsBranchExist(ctx, pr.BaseRepoID, targetBranch)
	if err != nil {
		return err
	}
	if !exist {
		return git_model.ErrBranchNotExist{
			RepoID:     pr.BaseRepoID,
			BranchName: targetBranch,
		}
	}

	// Check if branches are equal
	branchesEqual, err := IsHeadEqualWithBranch(ctx, pr, targetBranch)
	if err != nil {
		return err
	}
	if branchesEqual {
		return git_model.ErrBranchesEqual{
			HeadBranchName: pr.HeadBranch,
			BaseBranchName: targetBranch,
		}
	}

	// Check if pull request for the new target branch already exists
	existingPr, err := issues_model.GetUnmergedPullRequest(ctx, pr.HeadRepoID, pr.BaseRepoID, pr.HeadBranch, targetBranch, issues_model.PullRequestFlowGithub)
	if existingPr != nil {
		return issues_model.ErrPullRequestAlreadyExists{
			ID:         existingPr.ID,
			IssueID:    existingPr.Index,
			HeadRepoID: existingPr.HeadRepoID,
			BaseRepoID: existingPr.BaseRepoID,
			HeadBranch: existingPr.HeadBranch,
			BaseBranch: existingPr.BaseBranch,
		}
	}
	if err != nil && !issues_model.IsErrPullRequestNotExist(err) {
		return err
	}

	oldSHAs, err := git_model.FindBranchesByRepoAndBranchName(ctx, map[int64]string{pr.BaseRepoID: pr.BaseBranch})
	if err != nil {
		return err
	}

	// Set new target branch
	oldBranch := pr.BaseBranch
	pr.BaseBranch = targetBranch

	// Refresh patch
	if err := checkPullRequestBranchMergeable(ctx, pr); err != nil {
		return err
	}

	// Update target branch, PR diff and status
	// This is the same as markPullRequestAsMergeable in check service, but also updates base_branch
	if pr.Status == issues_model.PullRequestStatusChecking {
		pr.Status = issues_model.PullRequestStatusMergeable
	}

	// add first push codes comment
	err = db.WithTx(ctx, func(ctx context.Context) error {
		// The UPDATE acquires the transaction lock, if the UPDATE succeeds, it should have updated one row (the "base_branch" is changed)
		// If no row is updated, it means the PR has been merged or closed in the meantime
		updated, err := pr.UpdateColsIfNotMerged(ctx, "merge_base", "status", "conflicted_files", "changed_protected_files", "base_branch")
		if err != nil {
			return err
		}
		if updated == 0 {
			return util.ErrorWrap(util.ErrInvalidArgument, "pull request status has changed")
		}
		if err := DisableAutoMergeIfNotWriter(ctx, doer, pr, "base_changed"); err != nil {
			return err
		}

		if err := syncCommitDivergence(ctx, pr); err != nil {
			return fmt.Errorf("syncCommitDivergence: %w", err)
		}

		// The "official" flag of existing reviews was computed against the previous
		// target branch's protection rules, so re-evaluate it against the new branch.
		// Otherwise a stale official approval could bypass the new branch's protection.
		pr.Issue.PullRequest = pr
		if err := issues_model.RecalculateReviewsOfficial(ctx, pr.Issue); err != nil {
			return fmt.Errorf("RecalculateReviewsOfficial: %w", err)
		}

		// Create comment
		options := &issues_model.CreateCommentOptions{
			Type:   issues_model.CommentTypeChangeTargetBranch,
			Doer:   doer,
			Repo:   pr.Issue.Repo,
			Issue:  pr.Issue,
			OldRef: oldBranch,
			NewRef: targetBranch,
		}
		if _, err = issues_model.CreateComment(ctx, options); err != nil {
			return fmt.Errorf("CreateChangeTargetBranchComment: %w", err)
		}

		// Delete all old push comments and insert new push comments
		if _, err := db.GetEngine(ctx).Where("issue_id = ?", pr.IssueID).
			And("type = ?", issues_model.CommentTypePullRequestPush).
			NoAutoCondition().
			Delete(new(issues_model.Comment)); err != nil {
			return err
		}

		_, _, err = CreatePushPullComment(ctx, doer, pr, git.BranchPrefix+pr.BaseBranch, pr.GetGitHeadRefName(), false)
		return err
	})
	if err != nil {
		return err
	}
	releaser()
	notify_service.PullRequestChangeTargetBranch(ctx, doer, pr, oldBranch, oldSHAs[pr.BaseRepoID])
	return nil
}

// ReopenPullRequest reopens a closed pull request unless another one is open for the same branches or its head branch is gone
func ReopenPullRequest(ctx context.Context, issue *issues_model.Issue, doer *user_model.User) error {
	if err := issue.LoadPullRequest(ctx); err != nil {
		return err
	}
	pr := issue.PullRequest
	if other, err := issues_model.GetUnmergedPullRequest(ctx, pr.HeadRepoID, pr.BaseRepoID, pr.HeadBranch, pr.BaseBranch, pr.Flow); err == nil {
		if err := issue.LoadRepo(ctx); err != nil {
			return err
		}
		return util.ErrorWrapTranslatable(issues_model.ErrPullRequestAlreadyExists{
			ID:         other.ID,
			IssueID:    other.Index,
			HeadRepoID: other.HeadRepoID,
			BaseRepoID: other.BaseRepoID,
			HeadBranch: other.HeadBranch,
			BaseBranch: other.BaseBranch,
		}, "repo.pulls.open_unmerged_pull_exists_link", htmlutil.HTMLFormat(`<a href="%s/pulls/%d">#%d</a>`, issue.Repo.Link(), other.Index, other.Index))
	} else if !issues_model.IsErrPullRequestNotExist(err) {
		return err
	}
	if pr.Flow == issues_model.PullRequestFlowGithub {
		headBranch, err := git_model.GetBranchExisting(ctx, pr.HeadRepoID, pr.HeadBranch)
		if git_model.IsErrBranchNotExist(err) {
			return util.ErrorWrapTranslatable(err, "repo.pulls.cant_reopen_deleted_branch")
		} else if err != nil {
			return err
		}
		if err := headBranch.LoadPusher(ctx); err != nil {
			return err
		}
		pusher := headBranch.Pusher
		if pusher == nil {
			pusher = doer
		}
		if err := syncReopenedPullHead(ctx, pr, pusher); err != nil {
			return fmt.Errorf("syncReopenedPullHead: %w", err)
		}
	}
	// the last check result may be for an older head
	if !markPullRequestStatusAsChecking(ctx, pr) {
		return util.ErrorWrap(util.ErrInvalidArgument, "pull request status has changed")
	}
	return issue_service.ReopenIssue(ctx, issue, doer, "")
}

// syncReopenedPullHead catches up on the pushes to the head branch, they are not processed while the pull request is closed
func syncReopenedPullHead(ctx context.Context, pr *issues_model.PullRequest, pusher *user_model.User) error {
	oldCommitID, newCommitID, err := syncPullHead(ctx, pusher, pr, fetchHeadCommit)
	if err != nil || oldCommitID == "" || oldCommitID == newCommitID {
		return err
	}

	_, _, err = gitcmd.NewCommand("merge-base", "--is-ancestor").AddDynamicArguments(oldCommitID, newCommitID).WithRepo(pr.BaseRepo).RunStdString(ctx)
	if err != nil && !gitcmd.IsErrorExitCode(err, 1) {
		return err
	}
	isForcePush := err != nil
	comment, created, err := CreatePushPullComment(ctx, pusher, pr, oldCommitID, newCommitID, isForcePush)
	if err != nil {
		log.Error("CreatePushPullComment: %v", err)
	} else if created {
		notify_service.PullRequestPushCommits(ctx, pusher, pr, comment)
	}
	if err := InvalidateCodeComments(ctx, issues_model.PullRequestList{pr}, pr.HeadRepo, pr.HeadBranch); err != nil {
		log.Error("InvalidateCodeComments: %v", err)
	}
	return nil
}

// syncReviews updates which reviews are stale for the new head and dismisses stale approvals if configured.
// The caller must hold the review lock, and send the notifications for the returned comments after releasing it.
func syncReviews(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest, oldHeadCommitID, newHeadCommitID string) ([]*issues_model.Comment, error) {
	reviews, err := issues_model.FindReviews(ctx, issues_model.FindReviewOptions{
		ListOptions: db.ListOptionsAll,
		IssueID:     pr.IssueID,
		Types:       []issues_model.ReviewType{issues_model.ReviewTypeApprove, issues_model.ReviewTypeReject, issues_model.ReviewTypeComment},
	})
	if err != nil {
		return nil, err
	}
	reviewedCommitID := func(review *issues_model.Review) string {
		return cmp.Or(review.CommitID, oldHeadCommitID) // migrated reviews have no commit
	}
	commitIDs := make(container.Set[string])
	for _, review := range reviews {
		commitIDs.Add(reviewedCommitID(review))
	}
	changedCommitIDs, err := findChangedCommits(ctx, pr, commitIDs, newHeadCommitID)
	if err != nil {
		return nil, err
	}

	changedReviewIDs := make(map[bool][]int64)
	var staleApprovals issues_model.ReviewList
	for _, review := range reviews {
		stale := changedCommitIDs.Contains(reviewedCommitID(review)) || review.CommitID == "" && review.Stale
		if stale != review.Stale {
			changedReviewIDs[stale] = append(changedReviewIDs[stale], review.ID)
		}
		if stale && !review.Dismissed && review.Type == issues_model.ReviewTypeApprove {
			staleApprovals = append(staleApprovals, review)
		}
	}
	return db.WithTx2(ctx, func(ctx context.Context) ([]*issues_model.Comment, error) {
		for stale, reviewIDs := range changedReviewIDs {
			if err := issues_model.UpdateReviewsStale(ctx, reviewIDs, stale); err != nil {
				return nil, err
			}
		}
		return dismissStaleApprovals(ctx, doer, pr, staleApprovals)
	})
}

// findChangedCommits returns the commits with other content than the head.
// Commits that can't be compared are included, approvals must not outlive them.
func findChangedCommits(ctx context.Context, pr *issues_model.PullRequest, commitIDs container.Set[string], headCommitID string) (container.Set[string], error) {
	changedCommitIDs := make(container.Set[string])
	commitIDs.Remove(headCommitID)
	if len(commitIDs) == 0 {
		return changedCommitIDs, nil
	}
	prCtx, cancel, err := createTemporaryRepoForPR(ctx, pr)
	if err != nil {
		return nil, err
	}
	defer cancel()

	for commitID := range commitIDs {
		changed, err := checkIfHeadContentChanged(ctx, prCtx.tmpRepo, tmpRepoBaseBranch, commitID, headCommitID)
		if ctx.Err() != nil { // a shutdown must not dismiss approvals
			return nil, ctx.Err()
		} else if err != nil {
			log.Error("checkIfHeadContentChanged %-v: %v", pr, err)
		}
		if changed || err != nil {
			changedCommitIDs.Add(commitID)
		}
	}
	return changedCommitIDs, nil
}

// RemoveScheduledAutoMerge cancels a previously scheduled pull request
func RemoveScheduledAutoMerge(ctx context.Context, doer *user_model.User, pull *issues_model.PullRequest, reason string) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		if n, err := pull_model.DeleteScheduledAutoMerge(ctx, pull.ID); err != nil {
			return err
		} else if n == 0 {
			return nil
		}
		_, err := issues_model.CreatePullRequestComment(ctx, issues_model.CommentTypePRUnScheduledToAutoMerge, pull, doer, reason)
		return err
	})
}

func DisableAutoMergeIfNotWriter(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest, reason string) error {
	if exist, err := db.Exist[pull_model.AutoMerge](ctx, builder.Eq{"pull_id": pr.ID}); err != nil || !exist {
		return err
	}
	if err := pr.LoadBaseRepo(ctx); err != nil {
		return err
	}
	if perm, err := access_model.GetDoerRepoPermission(ctx, pr.BaseRepo, doer); err != nil || perm.CanWrite(unit.TypeCode) {
		return err
	}
	return RemoveScheduledAutoMerge(ctx, doer, pr, reason)
}

type TestPullRequestOptions struct {
	RepoID      int64
	Doer        *user_model.User
	Branch      string
	IsSync      bool // true: synchronize the pull requests from the pushed branch; false: only re-check the ones targeting the branch
	IsForcePush bool
	OldCommitID string
	NewCommitID string
}

// AddTestPullRequestTask adds new test tasks by given head/base repository and head/base branch,
// and generate new patch for testing as needed.
func AddTestPullRequestTask(opts TestPullRequestOptions) {
	log.Trace("AddTestPullRequestTask [head_repo_id: %d, head_branch: %s]: finding pull requests", opts.RepoID, opts.Branch)
	graceful.GetManager().RunWithShutdownContext(func(ctx context.Context) {
		// this function does a lot of operations to various models, if the process gets killed in the middle,
		// there is no way to recover at the moment. The best workaround is to let end user push again.
		repo, err := repo_model.GetRepositoryByID(ctx, opts.RepoID)
		if err != nil {
			log.Error("GetRepositoryByID: %v", err)
			return
		}
		// left to the sync task of the push: a conflict check without the sync could make them mergeable too early
		var headBranchPRs issues_model.PullRequestList
		if opts.IsSync {
			headBranchPRs, err = getPullRequestsToSync(ctx, opts.RepoID, opts.Branch)
			if err != nil {
				log.Error("Find pull requests [head_repo_id: %d, head_branch: %s]: %v", opts.RepoID, opts.Branch, err)
				return
			}
		}

		releasePRLocks := make([]globallock.ReleaseFunc, 0, len(headBranchPRs))
		checkingPRIDs := make([]int64, 0, len(headBranchPRs))
		for _, pr := range headBranchPRs {
			log.Trace("Updating PR[%d]: composing new test task", pr.ID)
			pr.HeadRepo = repo // avoid loading again
			if pr.Flow == issues_model.PullRequestFlowGithub {
				if _, _, err := syncPullHead(ctx, opts.Doer, pr, fetchHeadCommit); err != nil {
					log.Error("syncPullHead: %v", err)
					continue
				}
			} else {
				continue
			}

			// create push comment before check pull request status,
			// then when the status is mergeable, the comment is already in database, to make testing easy and stable
			comment, commentCreated, err := CreatePushPullComment(ctx, opts.Doer, pr, opts.OldCommitID, opts.NewCommitID, opts.IsForcePush)
			if err != nil {
				log.Error("CreatePushPullComment: %v", err)
			} else if commentCreated {
				notify_service.PullRequestPushCommits(ctx, opts.Doer, pr, comment)
			}

			// held until the pull request is synchronized: the conflict check takes this lock, so the pull request
			// can't become mergeable before the status checks of the new head are created
			release, err := globallock.Lock(ctx, getPullWorkingLockKey(pr.ID))
			if err != nil {
				log.Error("Lock %-v: %v", pr, err) // still checked after the sync, or its conflict status would stay stale
			} else {
				releasePRLocks = append(releasePRLocks, release)
			}
			if markPullRequestStatusAsChecking(ctx, pr) {
				checkingPRIDs = append(checkingPRIDs, pr.ID)
			}
		}

		if opts.IsSync {
			if err = headBranchPRs.LoadAttributes(ctx); err != nil {
				log.Error("PullRequestList.LoadAttributes: %v", err)
			}
			if invalidationErr := InvalidateCodeComments(ctx, headBranchPRs, repo, opts.Branch); invalidationErr != nil {
				log.Error("InvalidateCodeComments: %v", invalidationErr)
			}
			if err == nil {
				for _, pr := range headBranchPRs {
					objectFormat := git.ObjectFormatFromName(pr.BaseRepo.ObjectFormatName)
					if opts.NewCommitID != "" && opts.NewCommitID != objectFormat.EmptyObjectID().String() {
						newMergeBase, err := git.MergeBase(ctx, pr.BaseRepo, pr.BaseBranch, pr.GetGitHeadRefName())
						if err != nil {
							log.Error("MergeBase %-v: %v", pr, err)
						} else if pr.MergeBase != newMergeBase {
							pr.MergeBase = newMergeBase
							if _, err := pr.UpdateColsIfNotMerged(ctx, "merge_base"); err != nil {
								log.Error("Update merge base for %-v: %v", pr, err)
							}
						}
						if err = syncCommitDivergence(ctx, pr); err != nil {
							log.Error("syncCommitDivergence: %v", err)
						}
					}

					if !pr.IsWorkInProgress(ctx) {
						reviewNotifiers, err := issue_service.PullRequestCodeOwnersReview(ctx, pr)
						if err != nil {
							log.Error("PullRequestCodeOwnersReview: %v", err)
						}
						if len(reviewNotifiers) > 0 {
							issue_service.ReviewRequestNotify(ctx, pr.Issue, opts.Doer, reviewNotifiers)
						}
					}

					notify_service.PullRequestSynchronized(ctx, opts.Doer, pr, opts.OldCommitID, opts.NewCommitID)
				}
			}
		}

		for _, release := range releasePRLocks {
			release()
		}
		// The caller can be in a goroutine or a "push queue", "conflict check" can be time-consuming,
		// and the concurrency should be limited, so the conflict check will be done in another queue
		for _, prID := range checkingPRIDs {
			AddPullRequestToCheckQueue(prID)
		}

		log.Trace("AddTestPullRequestTask [base_repo_id: %d, base_branch: %s]: finding pull requests", opts.RepoID, opts.Branch)
		// The base repositories of baseBranchPRs are the same one (opts.RepoID)
		baseBranchPRs, err := issues_model.GetUnmergedPullRequestsByBaseInfo(ctx, opts.RepoID, opts.Branch)
		if err != nil {
			log.Error("Find pull requests [base_repo_id: %d, base_branch: %s]: %v", opts.RepoID, opts.Branch, err)
			return
		}
		for _, pr := range baseBranchPRs {
			pr.BaseRepo = repo // avoid loading again
			err = syncCommitDivergence(ctx, pr)
			if err != nil {
				if errors.Is(err, util.ErrNotExist) {
					log.Warn("Cannot test PR %s/%d with base=%s head=%s: no longer exists", pr.BaseRepo.FullName(), pr.IssueID, pr.BaseBranch, pr.HeadBranch)
				} else {
					log.Error("syncCommitDivergence: %v", err)
				}
				continue
			}
			StartPullRequestCheckDelayable(ctx, pr)
		}
	})
}

// checkIfPRContentChanged checks if diff to target branch has changed by push
// A commit can be considered to leave the PR untouched if the patch/diff with its merge base is unchanged
func checkIfPRContentChanged(ctx context.Context, pr *issues_model.PullRequest, oldCommitID, newCommitID string) (bool, error) {
	prCtx, cancel, err := createTemporaryRepoForPR(ctx, pr) // FIXME: why it still needs to create a temp repo, since the alongside calls like GetDiverging doesn't do so anymore
	if err != nil {
		log.Error("CreateTemporaryRepoForPR %-v: %v", pr, err)
		return false, err
	}
	defer cancel()

	return checkIfHeadContentChanged(ctx, prCtx.tmpRepo, tmpRepoBaseBranch, oldCommitID, newCommitID)
}

// checkIfHeadContentChanged reports whether a push changed what the head applies to the base branch, undecidable cases count as changed
func checkIfHeadContentChanged(ctx context.Context, repo git.RepositoryFacade, baseRef, oldCommitID, newCommitID string) (bool, error) {
	commitIDs := [2]string{oldCommitID, newCommitID}
	var mergeBases [2]string
	for i, commitID := range commitIDs {
		stdout, _, err := gitcmd.NewCommand("merge-base", "--all").AddDashesAndList(baseRef, commitID).WithRepo(repo).RunStdString(ctx)
		if err != nil {
			return false, fmt.Errorf("checkIfHeadContentChanged: %w", err)
		}
		if mergeBases[i] = strings.TrimSpace(stdout); strings.Contains(mergeBases[i], "\n") {
			return true, nil
		}
	}

	treeHash := oldCommitID
	if mergeBases[0] != mergeBases[1] {
		if err := gitcmd.NewCommand("merge-base", "--is-ancestor").AddDynamicArguments(mergeBases[0], mergeBases[1]).WithRepo(repo).RunWithStderr(ctx); gitcmd.IsErrorExitCode(err, 1) {
			return true, nil
		} else if err != nil {
			return false, fmt.Errorf("checkIfHeadContentChanged: %w", err)
		}
		mergedTree, conflict, _, err := git.MergeTree(ctx, repo, mergeBases[1], oldCommitID, "")
		if err != nil {
			return false, fmt.Errorf("checkIfHeadContentChanged: %w", err)
		} else if conflict {
			return true, nil
		}
		treeHash = mergedTree
	}
	err := gitcmd.NewCommand("diff-tree", "--quiet", "--ignore-submodules=none").AddDynamicArguments(treeHash, newCommitID).WithRepo(repo).RunWithStderr(ctx) // The base branch's .gitmodules can hide submodule changes.
	switch {
	case err == nil:
		return false, nil
	case gitcmd.IsErrorExitCode(err, 1):
		return true, nil
	default:
		return false, fmt.Errorf("checkIfHeadContentChanged: %w", err)
	}
}

// canPosterReadHeadRepo reports whether head commits may be copied to the base repository, where the poster could read them
func canPosterReadHeadRepo(ctx context.Context, pr *issues_model.PullRequest) (bool, error) {
	if pr.IsSameRepo() || pr.IssueID == 0 { // the doer's permission is checked before a pull request is created
		return true, nil
	}
	if err := pr.LoadHeadRepo(ctx); err != nil {
		return false, err
	} else if pr.HeadRepo == nil {
		return false, repo_model.ErrRepoNotExist{ID: pr.HeadRepoID}
	}
	if err := pr.LoadIssue(ctx); err != nil {
		return false, err
	}
	if err := pr.Issue.LoadPoster(ctx); err != nil {
		return false, err
	}
	perm, err := access_model.GetIndividualUserRepoPermission(ctx, pr.HeadRepo, pr.Issue.Poster)
	return perm.CanRead(unit.TypeCode), err
}

// getPullRequestsToSync returns the open pull requests that follow pushes to the head branch
func getPullRequestsToSync(ctx context.Context, headRepoID int64, headBranch string) (issues_model.PullRequestList, error) {
	prs, err := issues_model.GetUnmergedPullRequestsByHeadInfo(ctx, headRepoID, headBranch)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(prs, func(pr *issues_model.PullRequest) bool {
		canRead, err := canPosterReadHeadRepo(ctx, pr)
		if err != nil {
			log.Error("canPosterReadHeadRepo %-v: %v", pr, err)
		}
		return !canRead
	}), nil
}

// PushToBaseRepo fetches the head branch commit into the base repository and points the PR head ref at it.
// FIXME: Only update refs that actually changed?
func PushToBaseRepo(ctx context.Context, pr *issues_model.PullRequest) error {
	log.Trace("PushToBaseRepo[%d]: updating base repo ref '%s'", pr.BaseRepoID, pr.GetGitHeadRefName())

	headCommitID, err := fetchHeadCommit(ctx, pr)
	if err != nil {
		return err
	}
	if err := git.UpdateRef(ctx, pr.BaseRepo, pr.GetGitHeadRefName(), headCommitID); err != nil {
		return err
	}
	websocket_service.PublishPullHead(pr.ID)
	return nil
}

// syncPullHead points the head ref in the base repo at the commit returned by getHeadCommit. Reviews are handled first:
// once the ref has moved the new head could be merged. The old commit is empty if there was no head ref.
func syncPullHead(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest, getHeadCommit func(context.Context, *issues_model.PullRequest) (string, error)) (oldCommitID, newCommitID string, err error) {
	if err := pr.LoadBaseRepo(ctx); err != nil {
		return "", "", err
	}
	var dismissComments []*issues_model.Comment
	err = globallock.LockAndDo(ctx, getPullReviewLockKey(pr.ID), func(ctx context.Context) (err error) {
		if newCommitID, err = getHeadCommit(ctx, pr); err != nil { // inside the lock, or an older head could replace a newer one
			return err
		}
		if oldCommitID, err = git.GetFullCommitID(ctx, pr.BaseRepo, pr.GetGitHeadRefName()); err != nil && !git.IsErrNotExist(err) {
			return err
		}
		if dismissComments, err = syncReviews(ctx, doer, pr, oldCommitID, newCommitID); err != nil {
			return err
		}
		if oldCommitID == newCommitID {
			return nil
		}
		return git.UpdateRef(ctx, pr.BaseRepo, pr.GetGitHeadRefName(), newCommitID)
	})
	for _, comment := range dismissComments {
		notify_service.PullReviewDismiss(ctx, doer, comment.Review, comment)
	}
	if err == nil && oldCommitID != newCommitID {
		websocket_service.PublishPullHead(pr.ID)
	}
	return oldCommitID, newCommitID, err
}

// fetchHeadCommit fetches the head branch commit into the base repository without moving the PR head ref
func fetchHeadCommit(ctx context.Context, pr *issues_model.PullRequest) (string, error) {
	if err := pr.LoadHeadRepo(ctx); err != nil {
		return "", err
	}
	if err := pr.LoadBaseRepo(ctx); err != nil {
		return "", err
	}
	if err := pr.LoadIssue(ctx); err != nil {
		return "", err
	}
	if canRead, err := canPosterReadHeadRepo(ctx, pr); err != nil {
		return "", err
	} else if !canRead {
		return "", util.NewPermissionDeniedErrorf("the poster of the pull request can't read the head repository")
	}

	headCommitID, err := git.GetFullCommitID(ctx, pr.HeadRepo, git.BranchPrefix+pr.HeadBranch)
	if err != nil {
		return "", err
	}
	// fetch, not push: pushing objects FetchRemoteTempCommit already fetched races background repacks
	if err := git.FetchRemoteTempCommit(ctx, pr.BaseRepo, pr.HeadRepo, headCommitID); err != nil {
		return "", fmt.Errorf("unable to fetch head branch %s:%s into base repo %s, err: %w",
			pr.HeadRepo.FullName(), pr.HeadBranch, pr.BaseRepo.FullName(), err)
	}
	return headCommitID, nil
}

// UpdatePullsRefs update all the PRs head file pointers like /refs/pull/1/head so that it will be dependent by other operations
func UpdatePullsRefs(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, branch string, pullRequestID int64) {
	prs, err := getPullRequestsToSync(ctx, repo.ID, branch)
	if err != nil {
		log.Error("Find pull requests [head_repo_id: %d, head_branch: %s]: %v", repo.ID, branch, err)
	} else {
		for _, pr := range prs {
			log.Trace("Updating PR[%d]: composing new test task", pr.ID)
			if pr.Flow == issues_model.PullRequestFlowGithub {
				if pr.ID != pullRequestID { // "update branch" adds no content of the pusher
					if err := DisableAutoMergeIfNotWriter(ctx, doer, pr, "pushed_by_non_writer"); err != nil {
						log.Error("DisableAutoMergeIfNotWriter: %v", err)
					}
				}
				if _, _, err := syncPullHead(ctx, doer, pr, fetchHeadCommit); err != nil {
					log.Error("syncPullHead: %v", err)
				}
			}
		}
	}
}

// UpdateRefForAgit update refs/pull/id/head directly for a new agit flow pull request
func UpdateRefForAgit(ctx context.Context, pr *issues_model.PullRequest) (err error) {
	if err := pr.LoadBaseRepo(ctx); err != nil {
		return err
	}
	if err := git.UpdateRef(ctx, pr.BaseRepo, pr.GetGitHeadRefName(), pr.HeadCommitID); err != nil {
		return fmt.Errorf("unable to update ref %s for base repo %s, err: %w", pr.GetGitHeadRefName(), pr.BaseRepo.FullName(), err)
	}
	websocket_service.PublishPullHead(pr.ID)
	return syncCommitDivergence(ctx, pr)
}

// SyncAgitPullHead moves the head ref of an existing agit flow pull request from oldCommitID to pr.HeadCommitID, reviews are handled first
func SyncAgitPullHead(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest, oldCommitID string) error {
	if _, _, err := syncPullHead(ctx, doer, pr, func(ctx context.Context, pr *issues_model.PullRequest) (string, error) {
		_, err := ResolveHeadCommitID(ctx, pr, oldCommitID) // another push can have moved it
		return pr.HeadCommitID, err
	}); err != nil {
		return err
	}
	if err := syncCommitDivergence(ctx, pr); err != nil {
		log.Error("syncCommitDivergence %-v: %v", pr, err) // the head has moved, so the push succeeded
	}
	return nil
}

// retargetBranchPulls change target branch for all pull requests whose base branch is the branch
// Both branch and targetBranch must be in the same repo (for security reasons)
func retargetBranchPulls(ctx context.Context, doer *user_model.User, repoID int64, branch, targetBranch string) error {
	prs, err := issues_model.GetUnmergedPullRequestsByBaseInfo(ctx, repoID, branch)
	if err != nil {
		return err
	}

	if err := prs.LoadAttributes(ctx); err != nil {
		return err
	}

	var errs []error
	for _, pr := range prs {
		if err = pr.Issue.LoadRepo(ctx); err != nil {
			errs = append(errs, err)
		} else if err = ChangeTargetBranch(ctx, pr, doer, targetBranch); err != nil &&
			!issues_model.IsErrIssueIsClosed(err) && !IsErrPullRequestHasMerged(err) &&
			!issues_model.IsErrPullRequestAlreadyExists(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// AdjustPullsCausedByBranchDeleted close all the pull requests who's head branch is the branch
// Or Close all the plls who's base branch is the branch if setting.Repository.PullRequest.RetargetChildrenOnMerge is false.
// If it's true, Retarget all these pulls to the default branch.
func AdjustPullsCausedByBranchDeleted(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, branch string) error {
	// branch as head branch
	prs, err := issues_model.GetUnmergedPullRequestsByHeadInfo(ctx, repo.ID, branch)
	if err != nil {
		return err
	}

	if err := prs.LoadAttributes(ctx); err != nil {
		return err
	}
	prs.SetHeadRepo(repo)
	if err := prs.LoadRepositories(ctx); err != nil {
		return err
	}

	var errs []error
	for _, pr := range prs {
		if err = issue_service.CloseIssue(ctx, pr.Issue, doer, ""); err != nil && !issues_model.IsErrIssueIsClosed(err) && !issues_model.IsErrDependenciesLeft(err) {
			errs = append(errs, err)
		}
		if err == nil {
			if err := issues_model.AddDeletePRBranchComment(ctx, doer, pr.BaseRepo, pr.Issue.ID, pr.HeadBranch); err != nil {
				log.Error("AddDeletePRBranchComment: %v", err)
				errs = append(errs, err)
			}
		}
	}

	if setting.Repository.PullRequest.RetargetChildrenOnMerge {
		if err := retargetBranchPulls(ctx, doer, repo.ID, branch, repo.DefaultBranch); err != nil {
			log.Error("retargetBranchPulls failed: %v", err)
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	}

	// branch as base branch
	prs, err = issues_model.GetUnmergedPullRequestsByBaseInfo(ctx, repo.ID, branch)
	if err != nil {
		return err
	}

	if err := prs.LoadAttributes(ctx); err != nil {
		return err
	}
	prs.SetBaseRepo(repo)
	if err := prs.LoadRepositories(ctx); err != nil {
		return err
	}

	errs = nil
	for _, pr := range prs {
		if err = issues_model.AddDeletePRBranchComment(ctx, doer, pr.BaseRepo, pr.Issue.ID, pr.BaseBranch); err != nil {
			log.Error("AddDeletePRBranchComment: %v", err)
			errs = append(errs, err)
		}
		if err == nil {
			if err = issue_service.CloseIssue(ctx, pr.Issue, doer, ""); err != nil && !issues_model.IsErrIssueIsClosed(err) && !issues_model.IsErrDependenciesLeft(err) {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// CloseRepoBranchesPulls close all pull requests which head branches are in the given repository, but only whose base repo is not in the given repository
func CloseRepoBranchesPulls(ctx context.Context, doer *user_model.User, repo *repo_model.Repository) error {
	branches, _, err := git.GetBranchesByPath(ctx, repo, 0, 0)
	if err != nil {
		return err
	}

	var errs []error
	for _, branch := range branches {
		prs, err := issues_model.GetUnmergedPullRequestsByHeadInfo(ctx, repo.ID, branch)
		if err != nil {
			return err
		}

		if err = prs.LoadAttributes(ctx); err != nil {
			return err
		}

		for _, pr := range prs {
			// If the base repository for this pr is this repository there is no need to close it
			// as it is going to be deleted anyway
			if pr.BaseRepoID == repo.ID {
				continue
			}
			if err = issue_service.CloseIssue(ctx, pr.Issue, doer, ""); err != nil && !issues_model.IsErrIssueIsClosed(err) {
				errs = append(errs, err)
			}
		}
	}

	return errors.Join(errs...)
}

// GetSquashMergeCommitMessages returns the commit messages between head and merge base (if there is one)
func GetSquashMergeCommitMessages(ctx context.Context, pr *issues_model.PullRequest) (_ string, err error) {
	if err := pr.LoadIssue(ctx); err != nil {
		return "", err
	}

	if err := pr.Issue.LoadPoster(ctx); err != nil {
		return "", err
	}

	if pr.HeadRepo == nil {
		pr.HeadRepo, err = repo_model.GetRepositoryByID(ctx, pr.HeadRepoID)
		if err != nil {
			return "", err
		}
	}

	gitRepo, err := git.OpenRepositoryFromContext(ctx, pr.HeadRepo)
	if err != nil {
		return "", err
	}
	defer gitRepo.Close()

	var headCommitRef git.RefName
	if pr.Flow == issues_model.PullRequestFlowGithub {
		headCommitRef = git.RefNameFromBranch(pr.HeadBranch)
	} else {
		pr.HeadCommitID, err = gitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
		if err != nil {
			return "", err
		}
		headCommitRef = git.RefNameFromCommit(pr.HeadCommitID)
	}

	mergeBaseRef := git.RefNameFromCommit(pr.MergeBase)

	limit := setting.Repository.PullRequest.DefaultMergeMessageCommitsLimit

	limitedCommits, err := gitRepo.CommitsBetween(ctx, headCommitRef, mergeBaseRef, limit)
	if err != nil {
		return "", err
	}

	if err := pr.LoadBaseRepo(ctx); err != nil {
		return "", err
	}
	var mergeMessage string
	switch pr.BaseRepo.MustGetUnit(ctx, unit.TypePullRequests).PullRequestsConfig().DefaultSquashMergeMessage {
	case repo_model.SquashMergeMessageCommitMessages:
		mergeMessage = formatSquashMergeCommitMessages(limitedCommits)
	case repo_model.SquashMergeMessagePRBody:
		mergeMessage = strings.TrimSpace(pr.Issue.Content)
	}
	coAuthors := collectSquashMergeCommitCoAuthors(ctx, gitRepo, pr, headCommitRef, mergeBaseRef, limit, limitedCommits)
	return buildSquashMergeCommitMessages(mergeMessage, coAuthors), nil
}

func buildSquashMergeCommitMessages(mergeMessage string, coAuthors []string) string {
	if len(coAuthors) == 0 {
		return mergeMessage
	}

	msgContent, msgSep, msgTrailer := git.CommitMessageSplitTrailer(mergeMessage)
	if (msgSep == "" || msgSep == "\n\n") && msgTrailer == "" {
		msgContent = strings.TrimRightFunc(msgContent, unicode.IsSpace)
		msgSep = util.Iif(msgContent == "", "", "\n\n---------\n\n")
	}
	var sb strings.Builder
	sb.WriteString(msgContent)
	sb.WriteString(msgSep)
	if msgTrailer = strings.TrimSpace(msgTrailer); msgTrailer != "" {
		sb.WriteString(msgTrailer)
		sb.WriteRune('\n')
	}
	for _, author := range coAuthors {
		sb.WriteString(git.CoAuthoredByTrailer + ": ")
		sb.WriteString(author)
		sb.WriteRune('\n')
	}
	return sb.String()
}

func collectSquashMergeCommitCoAuthors(ctx context.Context, gitRepo *git.Repository, pr *issues_model.PullRequest, headCommitRef, mergeBaseRef git.RefName, limitFirst int, limitedCommits []*git.Commit) []string {
	posterSig := pr.Issue.Poster.NewGitSig().String()
	uniqueAuthors := make(container.Set[string])
	authors := make([]string, 0, len(limitedCommits))

	for _, commit := range limitedCommits {
		authorString := commit.Author.String()
		if uniqueAuthors.Add(authorString) && authorString != posterSig {
			// Compare use account as well to avoid adding the same author multiple times
			// when email addresses are private or multiple emails are used.
			commitUser, _ := user_model.GetUserByEmail(ctx, commit.Author.Email)
			if commitUser == nil || commitUser.ID != pr.Issue.Poster.ID {
				authors = append(authors, authorString)
			}
		}
	}

	// collect the remaining authors
	if limitFirst >= 0 && setting.Repository.PullRequest.DefaultMergeMessageAllAuthors {
		skip := limitFirst
		batchLimit := 30
		for {
			commits, err := gitRepo.CommitsBetween(ctx, headCommitRef, mergeBaseRef, batchLimit, skip)
			if err != nil {
				log.Error("Unable to get commits between: %s %s Error: %v", pr.HeadBranch, pr.MergeBase, err)
				return authors
			}
			if len(commits) == 0 {
				break
			}
			for _, commit := range commits {
				authorString := commit.Author.String()
				if uniqueAuthors.Add(authorString) && authorString != posterSig {
					commitUser, _ := user_model.GetUserByEmail(ctx, commit.Author.Email)
					if commitUser == nil || commitUser.ID != pr.Issue.Poster.ID {
						authors = append(authors, authorString)
					}
				}
			}
			skip += batchLimit
		}
	}
	return authors
}

func formatSquashMergeCommitMessages(commits []*git.Commit) string {
	maxMsgSize := setting.Repository.PullRequest.DefaultMergeMessageSize
	sb := &bytes.Buffer{}
	// commits list is in reverse chronological order
	for _, commit := range slices.Backward(commits) {
		msg := strings.TrimSpace(commit.MessageUTF8())
		if msg == "" {
			continue
		}

		// This format follows GitHub's squash commit message style,
		// even if there are other "* " in the commit message body, they are written as-is.
		// Maybe, ideally, we should indent those lines too.
		_, _ = fmt.Fprintf(sb, "* %s\n\n", msg)
		if maxMsgSize > 0 && sb.Len() >= maxMsgSize {
			break
		}
	}

	buf := bytes.TrimSpace(sb.Bytes())
	if maxMsgSize > 0 && len(buf) > maxMsgSize {
		buf = buf[:maxMsgSize]
		for {
			r, sz := utf8.DecodeLastRune(buf)
			if r == utf8.RuneError && sz == 1 {
				buf = buf[:len(buf)-1]
				continue
			}
			break
		}
		buf = append(buf, '.', '.', '.')
	}
	buf = append(buf, '\n', '\n')
	return util.UnsafeBytesToString(buf)
}

// GetIssuesAllCommitStatus returns a map of issue ID to a list of all statuses for the most recent commit as well as a map of issue ID to only the commit's latest status.
// The returned statuses are redacted for doer.
func GetIssuesAllCommitStatus(ctx context.Context, doer *user_model.User, issues issues_model.IssueList) (map[int64][]*git_model.CommitStatus, map[int64]*git_model.CommitStatus, error) {
	if err := issues.LoadPullRequests(ctx); err != nil {
		return nil, nil, err
	}
	if _, err := issues.LoadRepositories(ctx); err != nil {
		return nil, nil, err
	}

	var (
		gitRepos = make(map[int64]*git.Repository)
		res      = make(map[int64][]*git_model.CommitStatus)
		lastRes  = make(map[int64]*git_model.CommitStatus)
		err      error
	)
	defer func() {
		for _, gitRepo := range gitRepos {
			gitRepo.Close()
		}
	}()

	for _, issue := range issues {
		if !issue.IsPull {
			continue
		}
		gitRepo, ok := gitRepos[issue.RepoID]
		if !ok {
			gitRepo, err = git.OpenRepository(ctx, issue.Repo)
			if err != nil {
				log.Error("Cannot open git repository %-v for issue #%d[%d]. Error: %v", issue.Repo, issue.Index, issue.ID, err)
				continue
			}
			gitRepos[issue.RepoID] = gitRepo
		}

		statuses, lastStatus, err := getAllCommitStatus(ctx, doer, gitRepo, issue.PullRequest)
		if err != nil {
			log.Error("getAllCommitStatus: cant get commit statuses of pull [%d]: %v", issue.PullRequest.ID, err)
			continue
		}
		res[issue.PullRequest.ID] = statuses
		lastRes[issue.PullRequest.ID] = lastStatus
	}
	return res, lastRes, nil
}

// getAllCommitStatus get pr's commit statuses.
func getAllCommitStatus(ctx context.Context, doer *user_model.User, gitRepo *git.Repository, pr *issues_model.PullRequest) (statuses []*git_model.CommitStatus, lastStatus *git_model.CommitStatus, err error) {
	sha, shaErr := gitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
	if shaErr != nil {
		return nil, nil, shaErr
	}

	statuses, err = GetLatestPullCommitStatuses(ctx, pr.BaseRepo.ID, sha)
	for _, status := range statuses {
		status.Repo = pr.BaseRepo // the repo is already loaded, spare the permission lookup a query
	}
	// CalcCommitStatus copies a TargetURL out of the statuses, so hide before combining
	git_model.CommitStatusesApplyDoerPermission(ctx, doer, statuses)
	lastStatus = git_model.CalcCommitStatus(statuses)
	return statuses, lastStatus, err
}

// IsHeadEqualWithBranch returns if the commits of branchName are available in pull request head
func IsHeadEqualWithBranch(ctx context.Context, pr *issues_model.PullRequest, branchName string) (bool, error) {
	var err error
	if err = pr.LoadBaseRepo(ctx); err != nil {
		return false, err
	}
	baseGitRepo, err := git.OpenRepositoryFromContext(ctx, pr.BaseRepo)
	if err != nil {
		return false, err
	}
	defer baseGitRepo.Close()

	baseCommit, err := baseGitRepo.GetBranchCommit(ctx, branchName)
	if err != nil {
		return false, err
	}

	if err = pr.LoadHeadRepo(ctx); err != nil {
		return false, err
	}
	var headGitRepo *git.Repository
	if pr.HeadRepoID == pr.BaseRepoID {
		headGitRepo = baseGitRepo
	} else {
		headGitRepo, err = git.OpenRepositoryFromContext(ctx, pr.HeadRepo)
		if err != nil {
			return false, err
		}
		defer headGitRepo.Close()
	}

	var headCommit *git.Commit
	if pr.Flow == issues_model.PullRequestFlowGithub {
		headCommit, err = headGitRepo.GetBranchCommit(ctx, pr.HeadBranch)
		if err != nil {
			return false, err
		}
	} else {
		pr.HeadCommitID, err = baseGitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
		if err != nil {
			return false, err
		}
		if headCommit, err = baseGitRepo.GetCommit(ctx, pr.HeadCommitID); err != nil {
			return false, err
		}
	}
	return baseCommit.HasPreviousCommit(ctx, baseGitRepo, headCommit.ID)
}

type CommitInfo struct {
	Summary               string `json:"summary"`
	CommitterOrAuthorName string `json:"committer_or_author_name"`
	ID                    string `json:"id"`
	ShortSha              string `json:"short_sha"`
	Time                  string `json:"time"`
}

// GetPullCommits returns all commits on given pull request and the last review commit sha
// Attention: The last review commit sha must be from the latest review whose commit id is not empty.
// So the type of the latest review cannot be "ReviewTypeRequest".
func GetPullCommits(ctx context.Context, baseGitRepo *git.Repository, doer *user_model.User, issue *issues_model.Issue) ([]CommitInfo, string, error) {
	pull := issue.PullRequest

	if err := pull.LoadBaseRepo(ctx); err != nil {
		return nil, "", err
	}
	baseRef := git.RefNameFromBranch(pull.BaseBranch)
	if pull.HasMerged {
		baseRef = git.RefName(pull.MergeBase)
	}
	compareInfo, err := git_service.GetCompareInfo(ctx, git_service.CompareBaseHead{
		BaseRepo:    pull.BaseRepo,
		BaseGitRepo: baseGitRepo,
		BaseRef:     baseRef,
		HeadRepo:    pull.BaseRepo,
		HeadGitRepo: baseGitRepo,
		HeadRef:     git.RefName(pull.GetGitHeadRefName()),
	}, false, false)
	if err != nil {
		return nil, "", err
	}

	commits := make([]CommitInfo, 0, len(compareInfo.Commits))

	for _, commit := range compareInfo.Commits {
		var committerOrAuthorName string
		var commitTime time.Time
		if commit.Author != nil {
			committerOrAuthorName = commit.Author.Name
			commitTime = commit.Author.When
		} else {
			committerOrAuthorName = commit.Committer.Name
			commitTime = commit.Committer.When
		}

		commits = append(commits, CommitInfo{
			Summary:               commit.MessageTitle(),
			CommitterOrAuthorName: committerOrAuthorName,
			ID:                    commit.ID.String(),
			ShortSha:              base.ShortSha(commit.ID.String()),
			Time:                  commitTime.Format(time.RFC3339),
		})
	}

	var lastReviewCommitID string
	if doer != nil {
		// get last review of current user and store information in context (if available)
		lastreview, err := issues_model.FindLatestReviews(ctx, issues_model.FindReviewOptions{
			IssueID:    issue.ID,
			ReviewerID: doer.ID,
			Types: []issues_model.ReviewType{
				issues_model.ReviewTypeApprove,
				issues_model.ReviewTypeComment,
				issues_model.ReviewTypeReject,
			},
		})

		if err != nil && !issues_model.IsErrReviewNotExist(err) {
			return nil, "", err
		}
		if len(lastreview) > 0 {
			lastReviewCommitID = lastreview[0].CommitID
		}
	}

	return commits, lastReviewCommitID, nil
}
