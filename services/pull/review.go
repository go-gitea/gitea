// Copyright 2019 The Gitea Authors.
// All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/util"
	"gitea.dev/services/gitdiff"
	notify_service "gitea.dev/services/notify"
)

// ErrDismissRequestOnClosedPR represents an error when a user tries to dismiss a review associated to a closed or merged PR.
type ErrDismissRequestOnClosedPR struct{}

// IsErrDismissRequestOnClosedPR checks if an error is an ErrDismissRequestOnClosedPR.
func IsErrDismissRequestOnClosedPR(err error) bool {
	_, ok := err.(ErrDismissRequestOnClosedPR)
	return ok
}

func (err ErrDismissRequestOnClosedPR) Error() string {
	return "can't dismiss a review associated to a closed or merged PR"
}

func (err ErrDismissRequestOnClosedPR) Unwrap() error {
	return util.ErrPermissionDenied
}

// ErrSubmitReviewOnClosedPR represents an error when a user tries to submit an approve or reject review associated to a closed or merged PR.
var ErrSubmitReviewOnClosedPR = errors.New("can't submit review for a closed or merged PR")

// checkInvalidation checks if the line of a code comment without a commit got changed by another commit.
// If the line got changed the comment is going to be invalidated.
func checkInvalidation(ctx context.Context, c *issues_model.Comment, repo *repo_model.Repository, headCommitID string) error {
	commitID, err := git.LineBlameCommitID(ctx, repo, headCommitID, c.TreePath, uint(c.Line))
	if err != nil && !gitcmd.IsStderr(err, gitcmd.StderrNoSuchPath, gitcmd.StderrFileNoEnoughLines, gitcmd.StderrBadObject) {
		return err
	}
	if err != nil || c.CommitSHA != "" && c.CommitSHA != commitID {
		c.Invalidated = true
		return issues_model.UpdateCodeCommentPosition(ctx, c)
	}
	return nil
}

func syncCodeComment(ctx context.Context, gitRepo *git.Repository, mergeBase string, comment *issues_model.Comment, headCommitID string) error {
	lines, intact, err := gitdiff.FollowCodeLinesInDiff(ctx, gitRepo, comment, mergeBase, headCommitID)
	if err != nil || lines == comment.CodeLines() {
		return err
	}
	comment.MoveCodeLines(lines, intact)
	return issues_model.UpdateCodeCommentPosition(ctx, comment)
}

// SyncCodeComments moves code comments along with their lines after a push and invalidates those whose lines changed
func SyncCodeComments(ctx context.Context, pr *issues_model.PullRequest) error {
	comments, err := db.Find[issues_model.Comment](ctx, issues_model.FindCommentsOptions{
		ListOptions: db.ListOptionsAll,
		Type:        issues_model.CommentTypeCode,
		Invalidated: optional.Some(false),
		IssueID:     pr.IssueID,
	})
	if err != nil || len(comments) == 0 {
		return err
	}
	if err := pr.LoadBaseRepo(ctx); err != nil {
		return err
	}
	gitRepo, err := git.OpenRepositoryFromContext(ctx, pr.BaseRepo)
	if err != nil {
		return err
	}
	defer gitRepo.Close()
	headCommitID, err := gitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
	if err != nil {
		return err
	}

	mergeBase, err := git.MergeBase(ctx, pr.BaseRepo, git.BranchPrefix+pr.BaseBranch, headCommitID) // the stored one can be from before the push
	if errors.Is(err, util.ErrNotExist) {
		mergeBase = pr.MergeBase
	} else if err != nil {
		return err
	}

	ctx = cache.WithCacheContext(ctx) // the comments of a file share its diff
	var errs []error
	blameTimedOut := false
	for _, comment := range comments {
		if comment.CodeCommitID() != "" {
			err = syncCodeComment(ctx, gitRepo, mergeBase, comment, headCommitID)
		} else if comment.Line > 0 && !blameTimedOut { // no second wait after a timeout
			err = checkInvalidation(ctx, comment, pr.BaseRepo, headCommitID)
			blameTimedOut = errors.Is(err, context.DeadlineExceeded)
		} else {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("comment %d: %w", comment.ID, err))
		}
	}
	return errors.Join(errs...)
}

// ReplyToCodeComment adds a comment to a conversation, codeCommitID is the commit the author saw the lines in
func ReplyToCodeComment(ctx context.Context, doer *user_model.User, issue *issues_model.Issue, parent *issues_model.Comment, content, codeCommitID string, attachments []string) (*issues_model.Comment, error) {
	if err := checkReviewerNotBlocked(ctx, doer, issue); err != nil {
		return nil, err
	}
	review, err := issues_model.GetReviewByID(ctx, parent.ReviewID)
	if err != nil {
		return nil, err
	} else if review.IssueID != issue.ID || parent.Type != issues_model.CommentTypeCode || (review.Type == issues_model.ReviewTypePending && review.ReviewerID != doer.ID) {
		return nil, issues_model.ErrReviewNotExist{ID: review.ID}
	}

	opts := &issues_model.CreateCommentOptions{
		Type: issues_model.CommentTypeCode, Doer: doer, Repo: issue.Repo, Issue: issue, Content: content, Attachments: attachments,
		ReviewID: review.ID, TreePath: parent.TreePath, CodeLines: parent.CodeLines(), CodeThreadID: cmp.Or(parent.CodeThreadID(), parent.ID),
		CommitSHA: parent.CommitSHA, Invalidated: parent.Invalidated, Patch: parent.Patch, CodeOriginal: new(parent.OriginalCodeLines()),
	}
	gitRepo, err := git.OpenRepositoryFromContext(ctx, issue.Repo)
	if err != nil {
		return nil, err
	}
	defer gitRepo.Close()
	if lines, intact, err := gitdiff.FollowCodeLines(ctx, gitRepo, parent, codeCommitID); err != nil {
		return nil, err
	} else if !intact && lines.End != 0 {
		opts.CodeBeforeChange = &lines
	}
	comment, err := issues_model.CreateComment(ctx, opts)
	if err != nil {
		return nil, err
	}

	mentions, err := issues_model.FindAndUpdateIssueMentions(ctx, issue, doer, comment.Content)
	if err != nil {
		return nil, err
	}

	notify_service.CreateIssueComment(ctx, doer, issue.Repo, issue, comment, mentions)

	return comment, nil
}

// CreateCodeComment starts a conversation on a code line in the current pending review, creating it if necessary.
// When pendingReview=false the review gets submitted.
func CreateCodeComment(ctx context.Context, doer *user_model.User, gitRepo *git.Repository, issue *issues_model.Issue, lines issues_model.CodeLines, content, treePath string, pendingReview bool, latestCommitID string, attachments []string, whitespace ...string) (_ *issues_model.Comment, err error) {
	if latestCommitID != "" {
		fullCommitID, err := gitRepo.ConvertToGitID(ctx, latestCommitID)
		if err != nil {
			return nil, err
		}
		latestCommitID = fullCommitID.String()
	}
	if err := checkReviewerNotBlocked(ctx, doer, issue); err != nil {
		return nil, err
	}
	opts := issues_model.CreateCommentOptions{
		Type: issues_model.CommentTypeCode, Doer: doer, Repo: issue.Repo, Issue: issue,
		CodeLines: lines, Content: content, TreePath: treePath, Attachments: attachments,
	}
	if !lines.Valid() {
		return nil, util.NewInvalidArgumentErrorf("invalid code comment line range %d to %d", lines.Start, lines.End)
	}

	// Create a pending review and its comment in a single transaction
	// to avoid failed code comment creation leaving a pending review without any comments
	comment, err := db.WithTx2(ctx, func(ctx context.Context) (*issues_model.Comment, error) {
		curReview, err := issues_model.GetCurrentReview(ctx, doer, issue)
		if errors.Is(err, util.ErrNotExist) {
			// create a new pending review for the code comment
			if curReview, err = issues_model.CreateReview(ctx, issues_model.CreateReviewOptions{
				Type:     issues_model.ReviewTypePending,
				Reviewer: doer,
				Issue:    issue,
				Official: false,
				CommitID: latestCommitID,
			}); err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}
		// add the code comment to the pending review
		return createCodeComment(ctx, &opts, curReview, latestCommitID, util.OptionalArg(whitespace))
	})
	if err != nil {
		return nil, err
	}

	if !pendingReview {
		// Doer is creating a submitted review, so submit the pending review we've just created,
		// then the comment shows up in the issue view
		if _, _, err = SubmitReview(ctx, doer, gitRepo, issue, issues_model.ReviewTypeComment, "", latestCommitID, nil); err != nil {
			return nil, err
		}
	}

	// NOTICE: if it's a pending review the notifications will not be fired until user submit review.

	return comment, nil
}

func checkReviewerNotBlocked(ctx context.Context, doer *user_model.User, issue *issues_model.Issue) error {
	if err := issue.LoadRepo(ctx); err != nil {
		return err
	}
	if !user_model.IsUserBlockedBy(ctx, doer, issue.PosterID, issue.Repo.OwnerID) || access_model.IsUserRepoAdmin(ctx, issue.Repo, doer) {
		return nil
	}
	if !user_model.IsUserBlockedBy(ctx, doer, issue.Repo.OwnerID) { // the author's block must not keep official reviewers from requesting changes
		if official, err := issues_model.IsOfficialReviewer(ctx, issue, doer); err != nil || official {
			return err
		}
	}
	return util.ErrorWrapTranslatable(user_model.ErrBlockedUser, "repo.issues.comment.blocked_user")
}

func createCodeComment(ctx context.Context, opts *issues_model.CreateCommentOptions, review *issues_model.Review, latestCommitID, whitespace string) (*issues_model.Comment, error) {
	opts.ReviewID = review.ID
	line, treePath, issue := opts.CodeLines.End, opts.TreePath, opts.Issue
	if err := issue.LoadPullRequest(ctx); err != nil {
		return nil, fmt.Errorf("LoadPullRequest: %w", err)
	}
	pr := issue.PullRequest
	if err := pr.LoadBaseRepo(ctx); err != nil {
		return nil, fmt.Errorf("LoadBaseRepo: %w", err)
	}
	gitRepo, err := git.OpenRepositoryFromContext(ctx, pr.BaseRepo)
	if err != nil {
		return nil, fmt.Errorf("OpenRepositoryFromContext: %w", err)
	}
	defer gitRepo.Close()

	prHeadRef := pr.GetGitHeadRefName()
	if line > 0 {
		headRef := prHeadRef
		if commitID := cmp.Or(latestCommitID, review.CommitID); git.IsStringValidObjectID(nil, commitID) { // Older reviews can store revision expressions.
			headRef = commitID
		}
		opts.CommitSHA, err = git.LineBlameCommitID(ctx, pr.BaseRepo, headRef, treePath, uint(line))
		// Preserve attribution to the reviewed revision, falling back to the PR head if blame fails.
		if err != nil && !errors.Is(err, context.DeadlineExceeded) && headRef != prHeadRef { // no second wait after a timeout
			opts.CommitSHA, err = git.LineBlameCommitID(ctx, pr.BaseRepo, prHeadRef, treePath, uint(line))
		}
		if err != nil {
			log.Debug("LineBlame[%s, %s, %s, %d]: %v", prHeadRef, gitRepo.LogString(), treePath, line, err)
		}
	}

	headCommitID, err := gitRepo.GetRefCommitID(ctx, prHeadRef)
	if err != nil {
		return nil, fmt.Errorf("GetRefCommitID[%s]: %w", prHeadRef, err)
	}
	displayedCommit := func(commitID, fallback string) string {
		if commitID != "" && commitID != fallback {
			if perm, err := access_model.GetDoerRepoPermission(ctx, pr.BaseRepo, opts.Doer); err == nil && perm.CanRead(unit.TypeCode) { // the patch shows code of that commit
				if commit, err := gitRepo.GetCommit(ctx, commitID); err == nil {
					return commit.ID.String()
				}
			}
		}
		return fallback
	}
	leftCommitID := util.Iif(line < 0, opts.CodeLines.CommitID, opts.CodeLines.StartCommitID)
	beforeCommitID := displayedCommit(leftCommitID, pr.MergeBase)
	afterCommitID := displayedCommit(latestCommitID, headCommitID)
	opts.CommitSHA = cmp.Or(opts.CommitSHA, afterCommitID)
	opts.CodeLines.CommitID = util.Iif(line < 0, beforeCommitID, afterCommitID)
	if opts.CodeLines.CrossesSides() {
		opts.CodeLines.StartCommitID = util.Iif(line < 0, afterCommitID, beforeCommitID)
	}
	opts.Patch, err = gitdiff.GetCodeCommentPatch(ctx, gitRepo, beforeCommitID, afterCommitID, treePath, opts.CodeLines, whitespace)
	if err != nil {
		return nil, err
	}
	comment, err := issues_model.CreateComment(ctx, opts)
	if err != nil {
		return nil, err
	}
	return comment, syncCodeComment(ctx, gitRepo, pr.MergeBase, comment, headCommitID)
}

// SubmitReview creates a review out of the existing pending review or creates a new one if no pending review exist
func SubmitReview(ctx context.Context, doer *user_model.User, gitRepo *git.Repository, issue *issues_model.Issue, reviewType issues_model.ReviewType, content, commitID string, attachmentUUIDs []string) (*issues_model.Review, *issues_model.Comment, error) {
	if commitID != "" {
		fullCommitID, err := gitRepo.ConvertToGitID(ctx, commitID)
		if err != nil {
			return nil, nil, err
		}
		commitID = fullCommitID.String()
	}
	if err := checkReviewerNotBlocked(ctx, doer, issue); err != nil {
		return nil, nil, err
	}

	if err := issue.LoadPullRequest(ctx); err != nil {
		return nil, nil, err
	}

	pr := issue.PullRequest
	var stale bool
	release := func() {}
	if reviewType != issues_model.ReviewTypeApprove && reviewType != issues_model.ReviewTypeReject {
		stale = false
	} else {
		if issue.IsClosed {
			return nil, nil, ErrSubmitReviewOnClosedPR
		}

		var err error
		if release, err = globallock.Lock(ctx, getPullReviewLockKey(pr.ID)); err != nil { // the head must not move until the review is stored
			return nil, nil, err
		}
		defer release()

		headCommitID, err := gitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
		if err != nil {
			return nil, nil, err
		}

		latest, err := issues_model.GetPullRequestByID(ctx, pr.ID)
		if err != nil {
			return nil, nil, err
		}
		stale = pr.BaseBranch != latest.BaseBranch // changed while waiting for the lock
		pr.BaseBranch = latest.BaseBranch
		if !stale && headCommitID != commitID {
			stale, err = checkIfPRContentChanged(ctx, pr, commitID, headCommitID)
			if err != nil {
				return nil, nil, err
			}
		}
	}

	review, comm, err := issues_model.SubmitReview(ctx, doer, issue, reviewType, content, commitID, stale, attachmentUUIDs)
	if err != nil {
		return nil, nil, err
	}
	release()
	if reviewType == issues_model.ReviewTypePending {
		return review, nil, nil
	}

	mentions, err := issues_model.FindAndUpdateIssueMentions(ctx, issue, doer, comm.Content)
	if err != nil {
		return nil, nil, err
	}

	notify_service.PullRequestReview(ctx, pr, review, comm, mentions)

	for _, lines := range review.CodeComments {
		for _, comments := range lines {
			for _, codeComment := range comments {
				mentions, err := issues_model.FindAndUpdateIssueMentions(ctx, issue, doer, codeComment.Content)
				if err != nil {
					return nil, nil, err
				}
				notify_service.PullRequestCodeComment(ctx, pr, codeComment, mentions)
			}
		}
	}

	return review, comm, nil
}

// markReviewsStale also dismisses the approvals if the branch protection asks for it, the caller must hold the review lock and notify about the returned comments
func markReviewsStale(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest) ([]*issues_model.Comment, error) {
	if err := issues_model.MarkReviewsAsStale(ctx, pr.IssueID); err != nil {
		return nil, err
	}
	pb, err := git_model.GetFirstMatchProtectedBranchRule(ctx, pr.BaseRepoID, pr.BaseBranch)
	if err != nil || pb == nil || !pb.DismissStaleApprovals {
		return nil, err
	}
	approvals, err := issues_model.FindReviews(ctx, issues_model.FindReviewOptions{
		ListOptions: db.ListOptionsAll,
		IssueID:     pr.IssueID,
		Types:       []issues_model.ReviewType{issues_model.ReviewTypeApprove},
		Dismissed:   optional.Some(false),
	})
	if err != nil {
		return nil, err
	}
	approvals = slices.DeleteFunc(approvals, func(review *issues_model.Review) bool { return !review.Stale })
	if err := approvals.LoadIssues(ctx); err != nil {
		return nil, err
	}

	comments := make([]*issues_model.Comment, 0, len(approvals))
	for _, review := range approvals {
		if err := issues_model.DismissReview(ctx, review, true); err != nil {
			return nil, err
		}

		comment, err := createDismissComment(ctx, doer, review, "Pull request changed, approval review dismissed automatically according to repository settings")
		if err != nil {
			return nil, err
		}
		comments = append(comments, comment)
	}
	return comments, nil
}

func createDismissComment(ctx context.Context, doer *user_model.User, review *issues_model.Review, message string) (*issues_model.Comment, error) {
	comment, err := issues_model.CreateComment(ctx, &issues_model.CreateCommentOptions{
		Doer:     doer,
		Content:  message,
		Type:     issues_model.CommentTypeDismissReview,
		ReviewID: review.ID,
		Issue:    review.Issue,
		Repo:     review.Issue.Repo,
	})
	if err != nil {
		return nil, err
	}
	comment.Review = review
	comment.Issue = review.Issue
	return comment, nil
}

// DismissReview dismissing stale review by repo admin
func DismissReview(ctx context.Context, reviewID, repoID int64, message string, doer *user_model.User, isDismiss, dismissPriors bool) (comment *issues_model.Comment, err error) {
	review, err := issues_model.GetReviewByID(ctx, reviewID)
	if err != nil {
		return nil, err
	}

	if review.Type != issues_model.ReviewTypeApprove && review.Type != issues_model.ReviewTypeReject {
		return nil, errors.New("not need to dismiss this review because it's type is not Approve or change request")
	}

	// load data for notify
	if err := review.LoadAttributes(ctx); err != nil {
		return nil, err
	}

	// Check if the review's repoID is the one we're currently expecting.
	if review.Issue.RepoID != repoID {
		return nil, errors.New("reviews's repository is not the same as the one we expect")
	}

	issue := review.Issue

	if issue.IsClosed {
		return nil, ErrDismissRequestOnClosedPR{}
	}

	if issue.IsPull {
		if err := issue.LoadPullRequest(ctx); err != nil {
			return nil, err
		}
		if issue.PullRequest.HasMerged {
			return nil, ErrDismissRequestOnClosedPR{}
		}
	}

	if err := issues_model.DismissReview(ctx, review, isDismiss); err != nil {
		return nil, err
	}

	if dismissPriors {
		reviews, err := issues_model.FindReviews(ctx, issues_model.FindReviewOptions{
			IssueID:    review.IssueID,
			ReviewerID: review.ReviewerID,
			Dismissed:  optional.Some(false),
		})
		if err != nil {
			return nil, err
		}
		for _, oldReview := range reviews {
			if err = issues_model.DismissReview(ctx, oldReview, true); err != nil {
				return nil, err
			}
		}
	}

	if !isDismiss {
		return nil, nil //nolint:nilnil // return nil because this is not a dismiss action
	}

	if err := review.Issue.LoadAttributes(ctx); err != nil {
		return nil, err
	}

	comment, err = createDismissComment(ctx, doer, review, message)
	if err != nil {
		return nil, err
	}

	notify_service.PullReviewDismiss(ctx, doer, review, comment)

	return comment, nil
}
