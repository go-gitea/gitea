// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issue

import (
	"context"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	notify_service "gitea.dev/services/notify"
)

func getReadableIssue(ctx context.Context, doer *user_model.User, issueID int64) (*issues_model.Issue, error) {
	issue, exist, err := db.GetByID[issues_model.Issue](ctx, issueID)
	if err != nil || !exist {
		return nil, err
	}
	if err := issue.LoadRepo(ctx); err != nil {
		return nil, err
	}
	perm, err := access_model.GetDoerRepoPermission(ctx, issue.Repo, doer)
	if err != nil || !perm.CanReadIssuesOrPulls(issue.IsPull) {
		return nil, err
	}
	return issue, nil
}

// NewCloseIssueOptions validates the close reason requested by doer
func NewCloseIssueOptions(ctx context.Context, doer *user_model.User, issue *issues_model.Issue, reason api.IssueStateReason, duplicateIssueID int64) (opts issues_model.CloseIssueOptions, _ error) {
	if issue.IsPull {
		return opts, nil
	}
	switch reason {
	case "", api.IssueStateReasonCompleted, api.IssueStateReasonNotPlanned:
		return issues_model.CloseIssueOptions{StateReason: reason}, nil
	case api.IssueStateReasonDuplicate:
	default:
		return opts, util.ErrorWrap(util.ErrUnprocessableContent, "invalid state reason %q for a closed issue", reason)
	}

	if duplicateIssueID == issue.ID {
		return opts, util.ErrorWrapTranslatable(util.ErrorWrap(util.ErrUnprocessableContent, "an issue cannot be a duplicate of itself"), "repo.issues.close_reason.duplicate_of_itself")
	}
	if duplicateIssueID != 0 {
		target, err := getReadableIssue(ctx, doer, duplicateIssueID)
		if err != nil {
			return opts, err
		}
		if target == nil {
			return opts, util.ErrorWrapTranslatable(util.ErrorWrap(util.ErrUnprocessableContent, "issue not found for duplicate_issue_id"), "repo.issues.close_reason.duplicate_not_found")
		}
	}
	return issues_model.CloseIssueOptions{StateReason: reason, DuplicateIssueID: duplicateIssueID}, nil
}

// LoadDuplicateIssues loads the issues which issue was closed as a duplicate of, now and in its timeline, except those doer cannot read
func LoadDuplicateIssues(ctx context.Context, doer *user_model.User, issue *issues_model.Issue) (err error) {
	targets := map[int64]*issues_model.Issue{0: nil}
	loadTarget := func(issueID int64) (*issues_model.Issue, error) {
		if _, loaded := targets[issueID]; !loaded {
			target, err := getReadableIssue(ctx, doer, issueID)
			if err != nil {
				return nil, err
			}
			if target != nil {
				if err := target.LoadPullRequest(ctx); err != nil {
					return nil, err
				}
			}
			targets[issueID] = target
		}
		return targets[issueID], nil
	}
	if issue.DuplicateIssue, err = loadTarget(issue.DuplicateIssueID); err != nil {
		return err
	}
	for _, comment := range issue.Comments {
		if comment.Type == issues_model.CommentTypeClose && comment.CommentMetaData != nil {
			if comment.DuplicateIssue, err = loadTarget(comment.CommentMetaData.DuplicateIssueID); err != nil {
				return err
			}
		}
	}
	return nil
}

// ChangeCloseReason changes the reason of a closed issue, it does nothing if the issue is already closed for that reason
func ChangeCloseReason(ctx context.Context, issue *issues_model.Issue, doer *user_model.User, opts issues_model.CloseIssueOptions) error {
	if issue.IsPull || issue.EffectiveStateReason() == util.IfZero(opts.StateReason, api.IssueStateReasonCompleted) {
		return nil
	}
	if err := issues_model.ChangeCloseReason(ctx, issue, doer, opts); err != nil {
		return err
	}
	notify_service.IssueChangeCloseReason(ctx, doer, issue)
	return nil
}

// CloseIssue close an issue.
func CloseIssue(ctx context.Context, issue *issues_model.Issue, doer *user_model.User, commitID string, opts ...issues_model.CloseIssueOptions) error {
	var comment *issues_model.Comment
	var stopwatchFinished bool
	if err := db.WithTx(ctx, func(ctx context.Context) error {
		var err error
		comment, err = issues_model.CloseIssue(ctx, issue, doer, opts...)
		if err != nil {
			if issues_model.IsErrDependenciesLeft(err) {
				if _, err := issues_model.FinishIssueStopwatch(ctx, doer, issue); err != nil {
					log.Error("Unable to stop stopwatch for issue[%d]#%d: %v", issue.ID, issue.Index, err)
				}
			}
			return err
		}

		stopwatchFinished, err = issues_model.FinishIssueStopwatch(ctx, doer, issue)
		return err
	}); err != nil {
		return err
	}

	// after the tx: publishing inside it would announce a change a rollback undoes
	if stopwatchFinished {
		notify_service.StopwatchChanged(ctx, doer)
	}

	notify_service.IssueChangeStatus(ctx, doer, commitID, issue, comment, true)

	return nil
}

// ReopenIssue reopen an issue.
// FIXME: If some issues dependent this one are closed, should we also reopen them?
func ReopenIssue(ctx context.Context, issue *issues_model.Issue, doer *user_model.User, commitID string) error {
	comment, err := issues_model.ReopenIssue(ctx, issue, doer)
	if err != nil {
		return err
	}

	notify_service.IssueChangeStatus(ctx, doer, commitID, issue, comment, false)

	return nil
}
