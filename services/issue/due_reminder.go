// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issue

import (
	"context"
	"time"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	user_model "gitea.dev/models/user"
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

// SendDueReminders notifies about the open issues and pull requests that are due in daysBefore days, at most once per day
func SendDueReminders(ctx context.Context, daysBefore int) error {
	now := timeutil.TimeStampNow().AsTime()
	dueDay := time.Date(now.Year(), now.Month(), now.Day()+daysBefore, 0, 0, 0, 0, now.Location())
	dueDate := dueDay.Format(time.DateOnly)

	state := &dueReminderState{}
	if err := system.AppState.Get(ctx, state); err != nil {
		return err
	}
	if state.LastDueDate == dueDate {
		return nil
	}

	issues, err := issues_model.FindOpenIssuesByDeadline(ctx, timeutil.TimeStamp(dueDay.Unix()), timeutil.TimeStamp(dueDay.AddDate(0, 0, 1).Unix()))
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

const maxOverdueReminderIssues = 100 // keeps the mail readable, it links to the full list

type overdueReminderState struct {
	LastDate string
}

func (overdueReminderState) StateName() string {
	return "issue-overdue-reminder"
}

// SendOverdueReminders notifies every assignee about their overdue open issues and pull requests, at most once per day
func SendOverdueReminders(ctx context.Context) error {
	now := timeutil.TimeStampNow()

	state := &overdueReminderState{}
	if err := system.AppState.Get(ctx, state); err != nil {
		return err
	}
	if state.LastDate == now.FormatDate() {
		return nil
	}
	// saved before sending, so that an interrupted run doesn't send the same mails again
	if err := system.AppState.Set(ctx, &overdueReminderState{LastDate: now.FormatDate()}); err != nil {
		return err
	}

	return db.Iterate(ctx, issues_model.OverdueAssigneesCond(now), func(ctx context.Context, assignee *user_model.User) error {
		issues, total, err := issues_model.FindOverdueIssuesByAssignee(ctx, assignee, now, maxOverdueReminderIssues)
		if err != nil {
			return err
		}
		if total > 0 {
			notify_service.IssuesOverdueReminder(ctx, assignee, issues, total)
		}
		return nil
	})
}
