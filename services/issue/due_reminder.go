// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issue

import (
	"context"
	"time"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/modules/system"
	"gitea.dev/modules/timeutil"
	notify_service "gitea.dev/services/notify"
)

type dueReminderState struct {
	LastDueDate string
}

func (dueReminderState) StateName() string {
	return "issue-due-reminder"
}

// SendDueReminders notifies about the open issues and pull requests that are due tomorrow, at most once per day
func SendDueReminders(ctx context.Context) error {
	now := timeutil.TimeStampNow().AsTime()
	tomorrow := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
	dueDate := tomorrow.Format(time.DateOnly)

	state := &dueReminderState{}
	if err := system.AppState.Get(ctx, state); err != nil {
		return err
	}
	if state.LastDueDate == dueDate {
		return nil
	}

	issues, err := issues_model.FindOpenIssuesByDeadline(ctx, timeutil.TimeStamp(tomorrow.Unix()), timeutil.TimeStamp(tomorrow.AddDate(0, 0, 1).Unix()))
	if err != nil {
		return err
	}
	// saved before sending, so that an interrupted run doesn't send the same mails again
	if err := system.AppState.Set(ctx, &dueReminderState{LastDueDate: dueDate}); err != nil {
		return err
	}
	for _, issue := range issues {
		notify_service.IssueDueReminder(ctx, issue)
	}
	return nil
}
