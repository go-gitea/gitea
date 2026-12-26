// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issue

import (
	"context"

	issues_model "gitea.dev/models/issues"
	notify_service "gitea.dev/services/notify"
)

// LockIssue locks an issue or pull request and notifies about it
func LockIssue(ctx context.Context, opts *issues_model.IssueLockOptions) error {
	if opts.Issue.IsLocked {
		return nil
	}
	if err := issues_model.LockIssue(ctx, opts); err != nil {
		return err
	}
	notify_service.IssueChangeLock(ctx, opts.Doer, opts.Issue)
	return nil
}

// UnlockIssue unlocks an issue or pull request and notifies about it
func UnlockIssue(ctx context.Context, opts *issues_model.IssueLockOptions) error {
	if !opts.Issue.IsLocked {
		return nil
	}
	if err := issues_model.UnlockIssue(ctx, opts); err != nil {
		return err
	}
	notify_service.IssueChangeLock(ctx, opts.Doer, opts.Issue)
	return nil
}
