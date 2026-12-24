// Copyright 2019 The Gitea Authors.
// All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"cmp"
	"context"
	"errors"
	"fmt"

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
	"gitea.dev/modules/log"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/util"
	"gitea.dev/services/gitdiff"
	notify_service "gitea.dev/services/notify"
)

func isErrBlameInvalidated(err error) bool {
	return gitcmd.IsStderr(err, gitcmd.StderrNoSuchPath, gitcmd.StderrFileNoEnoughLines, gitcmd.StderrBadObject)
}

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
	// FIXME differentiate between previous and proposed line
	commitID, err := git.LineBlameCommitID(ctx, repo, headCommitID, c.TreePath, uint(c.UnsignedLine()))
	if err != nil && !isErrBlameInvalidated(err) {
		return err
	}
	if err != nil || c.CommitSHA != "" && c.CommitSHA != commitID {
		c.Invalidated = true
		return issues_model.UpdateCodeCommentPosition(ctx, c)
	}
	return nil
}

func syncCodeComment(ctx context.Context, gitRepo *git.Repository, hunkCache *cache.EphemeralCache, mergeBase string, comment *issues_model.Comment, headCommitID string) error {
	commitID := util.Iif(comment.Line < 0, mergeBase, headCommitID)
	if comment.CodeCommitID() == commitID {
		return nil
	}
	startLine, line, intact, err := followCodeLines(ctx, gitRepo, hunkCache, comment, commitID)
	if err != nil {
		return err
	}
	if line == 0 {
		comment.Invalidated = true
		return issues_model.UpdateCodeCommentPosition(ctx, comment)
	}
	if line != comment.Line || !intact {
		if comment.Patch, err = gitdiff.GetCodeCommentPatch(ctx, gitRepo, mergeBase, headCommitID, comment.TreePath, line, startLine); err != nil {
			return err
		}
	}
	comment.Line, comment.CommentMetaData.CodeStartLine, comment.CommentMetaData.CodeCommitID = line, startLine, commitID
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

	hunkCache := cache.NewEphemeralCache()
	var errs []error // a comment that can't be followed must not keep the others on wrong lines
	blameTimedOut := false
	for _, comment := range comments {
		if comment.CodeCommitID() != "" {
			err = syncCodeComment(ctx, gitRepo, hunkCache, mergeBase, comment, headCommitID)
		} else if !blameTimedOut { // no second wait after a timeout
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

func ReplyToCodeComment(ctx context.Context, doer *user_model.User, issue *issues_model.Issue, parent *issues_model.Comment, content string, attachments []string) (*issues_model.Comment, error) {
	if err := checkReviewerNotBlocked(ctx, doer, issue); err != nil {
		return nil, err
	}
	review, err := issues_model.GetReviewByID(ctx, parent.ReviewID)
	if err != nil {
		return nil, err
	} else if review.IssueID != issue.ID || parent.Type != issues_model.CommentTypeCode || (review.Type == issues_model.ReviewTypePending && review.ReviewerID != doer.ID) {
		return nil, issues_model.ErrReviewNotExist{ID: review.ID}
	}

	comment, err := issues_model.CreateComment(ctx, &issues_model.CreateCommentOptions{
		Type: issues_model.CommentTypeCode, Doer: doer, Repo: issue.Repo, Issue: issue, Content: content, Attachments: attachments,
		ReviewID: review.ID, TreePath: parent.TreePath, LineNum: parent.Line, CodeStartLine: parent.CodeStartLine(),
		CodeCommitID: parent.CodeCommitID(), CodeThreadID: parent.CodeThreadID(),
		CommitSHA: parent.CommitSHA, Invalidated: parent.Invalidated, Patch: parent.Patch,
	})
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
func CreateCodeComment(ctx context.Context, doer *user_model.User, gitRepo *git.Repository, issue *issues_model.Issue, line int64, content, treePath string, pendingReview bool, latestCommitID string, attachments []string, startLines ...int64) (_ *issues_model.Comment, err error) {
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
		LineNum: line, Content: content, TreePath: treePath, Attachments: attachments, CodeStartLine: util.OptionalArg(startLines),
	}
	if startLine := opts.CodeStartLine; startLine > 0 && startLine > line || line < 0 && startLine < line {
		return nil, util.NewInvalidArgumentErrorf("invalid code comment line range %d to %d", startLine, line)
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
		return createCodeComment(ctx, &opts, curReview, latestCommitID)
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

func createCodeComment(ctx context.Context, opts *issues_model.CreateCommentOptions, review *issues_model.Review, latestCommitID string) (*issues_model.Comment, error) {
	opts.ReviewID = review.ID
	line, treePath, issue := opts.LineNum, opts.TreePath, opts.Issue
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
	opts.CommitSHA = cmp.Or(opts.CommitSHA, headCommitID)
	displayedCommitID := headCommitID
	if latestCommitID != "" && latestCommitID != headCommitID {
		// the ID can be of any commit in the repository, and the patch shows its code
		if perm, err := access_model.GetDoerRepoPermission(ctx, pr.BaseRepo, opts.Doer); err != nil {
			return nil, err
		} else if perm.CanRead(unit.TypeCode) {
			if commit, err := gitRepo.GetCommit(ctx, latestCommitID); err == nil {
				displayedCommitID = commit.ID.String()
			} else if !errors.Is(err, util.ErrNotExist) {
				return nil, err
			}
		}
	}
	opts.CodeCommitID = util.Iif(line < 0, pr.MergeBase, displayedCommitID)
	opts.Patch, err = gitdiff.GetCodeCommentPatch(ctx, gitRepo, pr.MergeBase, displayedCommitID, treePath, line, opts.CodeStartLine)
	if err != nil {
		return nil, err
	}
	comment, err := issues_model.CreateComment(ctx, opts)
	if err != nil {
		return nil, err
	}
	// the lines can have moved or changed since the displayed commit
	return comment, syncCodeComment(ctx, gitRepo, cache.NewEphemeralCache(), pr.MergeBase, comment, headCommitID)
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
	if reviewType != issues_model.ReviewTypeApprove && reviewType != issues_model.ReviewTypeReject {
		stale = false
	} else {
		if issue.IsClosed {
			return nil, nil, ErrSubmitReviewOnClosedPR
		}

		headCommitID, err := gitRepo.GetRefCommitID(ctx, pr.GetGitHeadRefName())
		if err != nil {
			return nil, nil, err
		}

		if headCommitID == commitID {
			stale = false
		} else {
			stale, _, err = checkIfPRContentChanged(ctx, pr, commitID, headCommitID)
			if err != nil {
				return nil, nil, err
			}
		}
	}

	review, comm, err := issues_model.SubmitReview(ctx, doer, issue, reviewType, content, commitID, stale, attachmentUUIDs)
	if err != nil {
		return nil, nil, err
	}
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

func MarkReviewsAsStale(ctx context.Context, doer *user_model.User, pr *issues_model.PullRequest) error {
	markErr := issues_model.MarkReviewsAsStale(ctx, pr.IssueID)
	pb, err := git_model.GetFirstMatchProtectedBranchRule(ctx, pr.BaseRepoID, pr.BaseBranch)
	if err != nil || pb == nil || !pb.DismissStaleApprovals {
		return errors.Join(markErr, err)
	}
	reviews, err := issues_model.FindReviews(ctx, issues_model.FindReviewOptions{
		ListOptions: db.ListOptionsAll,
		IssueID:     pr.IssueID,
		Types:       []issues_model.ReviewType{issues_model.ReviewTypeApprove},
		Dismissed:   optional.Some(false),
	})
	if err != nil {
		return errors.Join(markErr, err)
	}

	if err := reviews.LoadIssues(ctx); err != nil {
		return errors.Join(markErr, err)
	}

	comments := make([]*issues_model.Comment, 0, len(reviews))
	if err := db.WithTx(ctx, func(ctx context.Context) error {
		for _, review := range reviews {
			if err := issues_model.DismissReview(ctx, review, true); err != nil {
				return err
			}

			comment, err := issues_model.CreateComment(ctx, &issues_model.CreateCommentOptions{
				Doer:     doer,
				Content:  "Pull request changed, approval review dismissed automatically according to repository settings",
				Type:     issues_model.CommentTypeDismissReview,
				ReviewID: review.ID,
				Issue:    review.Issue,
				Repo:     review.Issue.Repo,
			})
			if err != nil {
				return err
			}

			comment.Review = review
			comment.Poster = doer
			comment.Issue = review.Issue
			comments = append(comments, comment)
		}
		return nil
	}); err != nil {
		return errors.Join(markErr, err)
	}

	for _, comment := range comments {
		notify_service.PullReviewDismiss(ctx, doer, comment.Review, comment)
	}
	return markErr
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

	comment, err = issues_model.CreateComment(ctx, &issues_model.CreateCommentOptions{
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
	comment.Poster = doer
	comment.Issue = review.Issue

	notify_service.PullReviewDismiss(ctx, doer, review, comment)

	return comment, nil
}
