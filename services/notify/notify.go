// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package notify

import (
	"context"

	actions_model "gitea.dev/models/actions"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	packages_model "gitea.dev/models/packages"
	project_model "gitea.dev/models/project"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/repository"
	api "gitea.dev/modules/structs"
)

var notifiers []Notifier

func recoverPanic() {
	if err := recover(); err != nil {
		log.Error("PANIC while notifying: %v\n%s", err, log.Stack(2))
	}
}

func dispatch(fn func(Notifier)) {
	defer recoverPanic()
	for _, notifier := range notifiers {
		fn(notifier)
	}
}

// RegisterNotifier providers method to receive notify messages
func RegisterNotifier(notifier Notifier) {
	go notifier.Run()
	notifiers = append(notifiers, notifier)
}

// NewWikiPage notifies creating new wiki pages to notifiers
func NewWikiPage(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, page, comment string) {
	dispatch(func(n Notifier) { n.NewWikiPage(ctx, doer, repo, page, comment) })
}

// EditWikiPage notifies editing or renaming wiki pages to notifiers
func EditWikiPage(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, page, comment string) {
	dispatch(func(n Notifier) { n.EditWikiPage(ctx, doer, repo, page, comment) })
}

// DeleteWikiPage notifies deleting wiki pages to notifiers
func DeleteWikiPage(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, page string) {
	dispatch(func(n Notifier) { n.DeleteWikiPage(ctx, doer, repo, page) })
}

func shouldSendCommentChangeNotification(ctx context.Context, comment *issues_model.Comment) bool {
	if err := comment.LoadReview(ctx); err != nil {
		log.Error("LoadReview: %v", err)
		return false
	} else if comment.Review != nil && comment.Review.Type == issues_model.ReviewTypePending {
		// Pending review comments updating should not triggered
		return false
	}
	return true
}

// CreateIssueComment notifies issue comment related message to notifiers
func CreateIssueComment(ctx context.Context, doer *user_model.User, repo *repo_model.Repository,
	issue *issues_model.Issue, comment *issues_model.Comment, mentions []*user_model.User,
) {
	defer recoverPanic()
	if !shouldSendCommentChangeNotification(ctx, comment) {
		return
	}
	dispatch(func(n Notifier) { n.CreateIssueComment(ctx, doer, repo, issue, comment, mentions) })
}

// NewIssue notifies new issue to notifiers
func NewIssue(ctx context.Context, issue *issues_model.Issue, mentions []*user_model.User) {
	dispatch(func(n Notifier) { n.NewIssue(ctx, issue, mentions) })
}

// IssueChangeStatus notifies close or reopen issue to notifiers
func IssueChangeStatus(ctx context.Context, doer *user_model.User, commitID string, issue *issues_model.Issue, actionComment *issues_model.Comment, closeOrReopen bool) {
	dispatch(func(n Notifier) { n.IssueChangeStatus(ctx, doer, commitID, issue, actionComment, closeOrReopen) })
}

// DeleteIssue notify when some issue deleted
func DeleteIssue(ctx context.Context, doer *user_model.User, issue *issues_model.Issue) {
	dispatch(func(n Notifier) { n.DeleteIssue(ctx, doer, issue) })
}

// MergePullRequest notifies merge pull request to notifiers
func MergePullRequest(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest) {
	dispatch(func(n Notifier) { n.MergePullRequest(ctx, doer, pr) })
}

func PullRequestMergeQueueChanged(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest, action api.HookIssueAction, reason issues_model.MergeQueueRemovalReason) {
	dispatch(func(n Notifier) { n.PullRequestMergeQueueChanged(ctx, doer, pr, action, reason) })
}

func MergeGroupChanged(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, entry *pull_model.MergeQueueEntry, action api.HookMergeGroupAction, reason string) {
	dispatch(func(n Notifier) { n.MergeGroupChanged(ctx, doer, repo, entry, action, reason) })
}

// AutoMergePullRequest notifies merge pull request to notifiers
func AutoMergePullRequest(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest) {
	dispatch(func(n Notifier) { n.AutoMergePullRequest(ctx, doer, pr) })
}

// NewPullRequest notifies new pull request to notifiers
func NewPullRequest(ctx context.Context, pr *issues_model.PullRequest, mentions []*user_model.User) {
	defer recoverPanic()
	if err := pr.LoadIssue(ctx); err != nil {
		log.Error("LoadIssue failed: %v", err)
		return
	}
	if err := pr.Issue.LoadPoster(ctx); err != nil {
		return
	}
	dispatch(func(n Notifier) { n.NewPullRequest(ctx, pr, mentions) })
}

// PullRequestSynchronized notifies Synchronized pull request
func PullRequestSynchronized(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest, before, after string) {
	dispatch(func(n Notifier) { n.PullRequestSynchronized(ctx, doer, pr, before, after) })
}

// PullRequestReview notifies new pull request review
func PullRequestReview(ctx context.Context, pr *issues_model.PullRequest, review *issues_model.Review, comment *issues_model.Comment, mentions []*user_model.User) {
	defer recoverPanic()
	if err := review.LoadReviewer(ctx); err != nil {
		log.Error("LoadReviewer failed: %v", err)
		return
	}
	dispatch(func(n Notifier) { n.PullRequestReview(ctx, pr, review, comment, mentions) })
}

// PullRequestCodeComment notifies new pull request code comment
func PullRequestCodeComment(ctx context.Context, pr *issues_model.PullRequest, comment *issues_model.Comment, mentions []*user_model.User) {
	defer recoverPanic()
	if err := comment.LoadPoster(ctx); err != nil {
		log.Error("LoadPoster: %v", err)
		return
	}
	dispatch(func(n Notifier) { n.PullRequestCodeComment(ctx, pr, comment, mentions) })
}

// PullRequestChangeTargetBranch notifies when a pull request's target branch was changed
func PullRequestChangeTargetBranch(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest, oldBranch, oldSHA string) {
	dispatch(func(n Notifier) { n.PullRequestChangeTargetBranch(ctx, doer, pr, oldBranch, oldSHA) })
}

// PullRequestPushCommits notifies when push commits to pull request's head branch
func PullRequestPushCommits(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest, comment *issues_model.Comment) {
	dispatch(func(n Notifier) { n.PullRequestPushCommits(ctx, doer, pr, comment) })
}

// PullReviewDismiss notifies when a review was dismissed by repo admin
func PullReviewDismiss(ctx context.Context, doer *user_model.User, review *issues_model.Review, comment *issues_model.Comment) {
	dispatch(func(n Notifier) { n.PullReviewDismiss(ctx, doer, review, comment) })
}

// UpdateComment notifies update comment to notifiers
func UpdateComment(ctx context.Context, doer *user_model.User, c *issues_model.Comment, oldContent string) {
	defer recoverPanic()
	if !shouldSendCommentChangeNotification(ctx, c) {
		return
	}
	dispatch(func(n Notifier) { n.UpdateComment(ctx, doer, c, oldContent) })
}

// DeleteComment notifies delete comment to notifiers
func DeleteComment(ctx context.Context, doer *user_model.User, c *issues_model.Comment) {
	defer recoverPanic()
	if !shouldSendCommentChangeNotification(ctx, c) {
		return
	}
	dispatch(func(n Notifier) { n.DeleteComment(ctx, doer, c) })
}

// NewRelease notifies new release to notifiers
func NewRelease(ctx context.Context, doer *user_model.User, rel *repo_model.Release) {
	defer recoverPanic()
	if err := rel.LoadAttributes(ctx); err != nil {
		log.Error("LoadPublisher: %v", err)
		return
	}
	dispatch(func(n Notifier) { n.NewRelease(ctx, doer, rel) })
}

// UpdateRelease notifies update release to notifiers
func UpdateRelease(ctx context.Context, doer *user_model.User, rel, oldRelease *repo_model.Release) {
	dispatch(func(n Notifier) { n.UpdateRelease(ctx, doer, rel, oldRelease) })
}

// DeleteRelease notifies delete release to notifiers
func DeleteRelease(ctx context.Context, doer *user_model.User, rel *repo_model.Release) {
	dispatch(func(n Notifier) { n.DeleteRelease(ctx, doer, rel) })
}

// IssueChangeMilestone notifies change milestone to notifiers
func IssueChangeMilestone(ctx context.Context, doer *user_model.User, issue *issues_model.Issue, oldMilestoneID int64) {
	dispatch(func(n Notifier) { n.IssueChangeMilestone(ctx, doer, issue, oldMilestoneID) })
}

// IssueChangeContent notifies change content to notifiers
func IssueChangeContent(ctx context.Context, doer *user_model.User, issue *issues_model.Issue, oldContent string) {
	dispatch(func(n Notifier) { n.IssueChangeContent(ctx, doer, issue, oldContent) })
}

// IssueChangeAssignee notifies change content to notifiers
func IssueChangeAssignee(ctx context.Context, doer *user_model.User, issue *issues_model.Issue, assignee *user_model.User, removed bool, comment *issues_model.Comment) {
	dispatch(func(n Notifier) { n.IssueChangeAssignee(ctx, doer, issue, assignee, removed, comment) })
}

// PullRequestReviewRequest notifies Request Review change
func PullRequestReviewRequest(ctx context.Context, doer *user_model.User, issue *issues_model.Issue, reviewer *user_model.User, isRequest bool, comment *issues_model.Comment) {
	dispatch(func(n Notifier) { n.PullRequestReviewRequest(ctx, doer, issue, reviewer, isRequest, comment) })
}

// IssueClearLabels notifies clear labels to notifiers
func IssueClearLabels(ctx context.Context, doer *user_model.User, issue *issues_model.Issue) {
	dispatch(func(n Notifier) { n.IssueClearLabels(ctx, doer, issue) })
}

// IssueChangeTitle notifies change title to notifiers
func IssueChangeTitle(ctx context.Context, doer *user_model.User, issue *issues_model.Issue, oldTitle string) {
	dispatch(func(n Notifier) { n.IssueChangeTitle(ctx, doer, issue, oldTitle) })
}

// IssueChangeRef notifies change reference to notifiers
func IssueChangeRef(ctx context.Context, doer *user_model.User, issue *issues_model.Issue, oldRef string) {
	dispatch(func(n Notifier) { n.IssueChangeRef(ctx, doer, issue, oldRef) })
}

// IssueChangeLabels notifies change labels to notifiers
func IssueChangeLabels(ctx context.Context, doer *user_model.User, issue *issues_model.Issue,
	addedLabels, removedLabels []*issues_model.Label,
) {
	dispatch(func(n Notifier) { n.IssueChangeLabels(ctx, doer, issue, addedLabels, removedLabels) })
}

func IssueChangeProjects(ctx context.Context, doer *user_model.User, issue *issues_model.Issue, addedProjectIDs, removedProjectIDs []int64) {
	dispatch(func(n Notifier) { n.IssueChangeProjects(ctx, doer, issue, addedProjectIDs, removedProjectIDs) })
}

func IssueChangeProjectColumn(ctx context.Context, doer *user_model.User, issue *issues_model.Issue, oldColumnID int64, newColumn *project_model.Column) {
	dispatch(func(n Notifier) { n.IssueChangeProjectColumn(ctx, doer, issue, oldColumnID, newColumn) })
}

// CreateRepository notifies create repository to notifiers
func CreateRepository(ctx context.Context, doer, u *user_model.User, repo *repo_model.Repository) {
	dispatch(func(n Notifier) { n.CreateRepository(ctx, doer, u, repo) })
}

// MigrateRepository notifies create repository to notifiers
func MigrateRepository(ctx context.Context, doer, u *user_model.User, repo *repo_model.Repository) {
	dispatch(func(n Notifier) { n.MigrateRepository(ctx, doer, u, repo) })
}

// TransferRepository notifies create repository to notifiers
func TransferRepository(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, oldOwner *user_model.User) {
	dispatch(func(n Notifier) { n.TransferRepository(ctx, doer, repo, oldOwner) })
}

// DeleteRepository notifies delete repository to notifiers
func DeleteRepository(ctx context.Context, doer *user_model.User, repo *repo_model.Repository) {
	dispatch(func(n Notifier) { n.DeleteRepository(ctx, doer, repo) })
}

// ForkRepository notifies fork repository to notifiers
func ForkRepository(ctx context.Context, doer *user_model.User, oldRepo, repo *repo_model.Repository) {
	dispatch(func(n Notifier) { n.ForkRepository(ctx, doer, oldRepo, repo) })
}

// RenameRepository notifies repository renamed
func RenameRepository(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, oldName string) {
	dispatch(func(n Notifier) { n.RenameRepository(ctx, doer, repo, oldName) })
}

// PushCommits notifies commits pushed to notifiers
func PushCommits(ctx context.Context, pusher *user_model.User, repo *repo_model.Repository, opts *repository.PushUpdateOptions, commits *repository.PushCommits) {
	dispatch(func(n Notifier) { n.PushCommits(ctx, pusher, repo, opts, commits) })
}

// CreateRef notifies branch or tag creation to notifiers
func CreateRef(ctx context.Context, pusher *user_model.User, repo *repo_model.Repository, refFullName git.RefName, refID string) {
	dispatch(func(n Notifier) { n.CreateRef(ctx, pusher, repo, refFullName, refID) })
}

// DeleteRef notifies branch or tag deletion to notifiers
func DeleteRef(ctx context.Context, pusher *user_model.User, repo *repo_model.Repository, refFullName git.RefName) {
	dispatch(func(n Notifier) { n.DeleteRef(ctx, pusher, repo, refFullName) })
}

// SyncPushCommits notifies commits pushed to notifiers
func SyncPushCommits(ctx context.Context, pusher *user_model.User, repo *repo_model.Repository, opts *repository.PushUpdateOptions, commits *repository.PushCommits) {
	dispatch(func(n Notifier) { n.SyncPushCommits(ctx, pusher, repo, opts, commits) })
}

// SyncCreateRef notifies branch or tag creation to notifiers
func SyncCreateRef(ctx context.Context, pusher *user_model.User, repo *repo_model.Repository, refFullName git.RefName, refID string) {
	dispatch(func(n Notifier) { n.SyncCreateRef(ctx, pusher, repo, refFullName, refID) })
}

// SyncDeleteRef notifies branch or tag deletion to notifiers
func SyncDeleteRef(ctx context.Context, pusher *user_model.User, repo *repo_model.Repository, refFullName git.RefName) {
	dispatch(func(n Notifier) { n.SyncDeleteRef(ctx, pusher, repo, refFullName) })
}

// RepoPendingTransfer notifies creation of pending transfer to notifiers
func RepoPendingTransfer(ctx context.Context, doer, newOwner *user_model.User, repo *repo_model.Repository) {
	dispatch(func(n Notifier) { n.RepoPendingTransfer(ctx, doer, newOwner, repo) })
}

// PackageCreate notifies creation of a package to notifiers
func PackageCreate(ctx context.Context, doer *user_model.User, pd *packages_model.PackageDescriptor) {
	dispatch(func(n Notifier) { n.PackageCreate(ctx, doer, pd) })
}

// PackageDelete notifies deletion of a package to notifiers
func PackageDelete(ctx context.Context, doer *user_model.User, pd *packages_model.PackageDescriptor) {
	dispatch(func(n Notifier) { n.PackageDelete(ctx, doer, pd) })
}

// ChangeDefaultBranch notifies change default branch to notifiers
func ChangeDefaultBranch(ctx context.Context, repo *repo_model.Repository) {
	dispatch(func(n Notifier) { n.ChangeDefaultBranch(ctx, repo) })
}

func CreateCommitStatus(ctx context.Context, repo *repo_model.Repository, commit *repository.PushCommit, sender *user_model.User, status *git_model.CommitStatus) {
	dispatch(func(n Notifier) { n.CreateCommitStatus(ctx, repo, commit, sender, status) })
}

// WorkflowRunStatusUpdate dispatches a workflow run status change to every registered notifier.
// Prefer the helpers in services/actions/notify.go over calling this directly;
// unless you are sure the caller has already resolved the correct sender and paired notifications.
func WorkflowRunStatusUpdate(ctx context.Context, repo *repo_model.Repository, sender *user_model.User, run *actions_model.ActionRun) {
	dispatch(func(n Notifier) { n.WorkflowRunStatusUpdate(ctx, repo, sender, run) })
}

// WorkflowJobStatusUpdate dispatches a workflow job status change to every registered notifier.
// Prefer the helpers in services/actions/notify.go over calling this directly;
// unless you are sure the caller has already resolved the correct sender and paired notifications.
func WorkflowJobStatusUpdate(ctx context.Context, repo *repo_model.Repository, sender *user_model.User, job *actions_model.ActionRunJob, task *actions_model.ActionTask) {
	dispatch(func(n Notifier) { n.WorkflowJobStatusUpdate(ctx, repo, sender, job, task) })
}

// Callers must invoke this after any DB write affecting the user's unread count.
func NotificationCountChange(ctx context.Context, userID int64) {
	dispatch(func(n Notifier) { n.NotificationCountChange(ctx, userID) })
}

// Callers must invoke this after any stopwatch start/stop/cancel so the user's connected tabs refresh.
func StopwatchChanged(ctx context.Context, user *user_model.User) {
	dispatch(func(n Notifier) { n.StopwatchChanged(ctx, user) })
}
