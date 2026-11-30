// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"context"
	"fmt"
	"time"

	issues_model "gitea.dev/models/issues"
	security_report_model "gitea.dev/models/security_report"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"
)

func optionalTime(ts timeutil.TimeStamp) *time.Time {
	if ts == 0 {
		return nil
	}
	return new(ts.AsTime())
}

// ToSecurityReport adds labels and guests only for triagers
func ToSecurityReport(ctx context.Context, report *security_report_model.Report, isTriager bool, doer *user_model.User) (*api.SecurityReport, error) {
	if err := report.LoadRepo(ctx); err != nil {
		return nil, err
	}
	if err := report.LoadReporter(ctx); err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/security/reports/%d", report.Index)
	result := &api.SecurityReport{
		UUID:             report.UUID,
		Number:           report.Index,
		Title:            report.Title,
		Content:          report.Content,
		State:            api.SecurityReportState(report.State.String()),
		Severity:         api.SecurityReportSeverity(report.Severity.String()),
		Reporter:         ToUser(ctx, report.Reporter, doer),
		ClosedByReporter: report.IsClosedByReporter(),
		AdvisoryURL:      report.AdvisoryURL,
		HTMLURL:          report.Repo.HTMLURL(ctx) + path,
		URL:              report.Repo.APIURL(ctx) + path,
		Created:          report.CreatedUnix.AsTime(),
		Updated:          report.UpdatedUnix.AsTime(),
		Closed:           optionalTime(report.ClosedUnix),
		Disclosed:        optionalTime(report.DisclosedUnix),
	}
	if report.DuplicateOfID != 0 {
		original, err := security_report_model.GetReportByID(ctx, report.DuplicateOfID)
		if err != nil {
			return nil, err
		}
		result.DuplicateOf = &api.SecurityReportDuplicateOf{
			Number:  original.Index,
			State:   api.SecurityReportState(original.State.String()),
			Created: original.CreatedUnix.AsTime(),
		}
	}
	if !isTriager {
		return result, nil
	}
	labels, err := security_report_model.GetLabels(ctx, report.ID)
	if err != nil {
		return nil, err
	}
	if err := report.Repo.LoadOwner(ctx); err != nil {
		return nil, err
	}
	result.Labels = ToLabelList(labels, report.Repo, report.Repo.Owner)
	guests, err := security_report_model.GetGuests(ctx, report.ID)
	if err != nil {
		return nil, err
	}
	result.Guests = ToUsers(ctx, doer, guests)
	return result, nil
}

// ToSecurityReportActivities expects the activities of one report
func ToSecurityReportActivities(ctx context.Context, report *security_report_model.Report, activities []*security_report_model.Activity, doer *user_model.User) ([]*api.SecurityReportActivity, error) {
	if err := security_report_model.LoadActivityPosters(ctx, activities); err != nil {
		return nil, err
	}
	if err := report.LoadRepo(ctx); err != nil {
		return nil, err
	}
	if err := report.Repo.LoadOwner(ctx); err != nil {
		return nil, err
	}
	labelIDs, userIDs, reportIDs := make(container.Set[int64]), make(container.Set[int64]), make(container.Set[int64])
	for _, activity := range activities {
		switch activity.Type {
		case security_report_model.ActivityStateChanged:
			if activity.RefID != 0 {
				reportIDs.Add(activity.RefID)
			}
		case security_report_model.ActivityLabelAdded, security_report_model.ActivityLabelRemoved:
			labelIDs.Add(activity.RefID)
		case security_report_model.ActivityGuestAdded, security_report_model.ActivityGuestRemoved:
			userIDs.Add(activity.RefID)
		}
	}
	labels, err := issues_model.GetLabelsByIDs(ctx, labelIDs.Values())
	if err != nil {
		return nil, err
	}
	labelMap := make(map[int64]*issues_model.Label, len(labels))
	for _, label := range labels {
		labelMap[label.ID] = label
	}
	users, err := user_model.GetUsersMapByIDs(ctx, userIDs.Values())
	if err != nil {
		return nil, err
	}
	reportIndexes, err := security_report_model.GetReportIndexes(ctx, reportIDs.Values())
	if err != nil {
		return nil, err
	}

	result := make([]*api.SecurityReportActivity, 0, len(activities))
	for _, activity := range activities {
		apiActivity := &api.SecurityReportActivity{
			ID:       activity.ID,
			Type:     api.SecurityReportActivityType(activity.Type.String()),
			Poster:   ToUser(ctx, activity.Poster, doer),
			Internal: activity.IsInternal,
			Body:     activity.Content,
			OldValue: activity.OldValue,
			NewValue: activity.NewValue,
			Created:  activity.CreatedUnix.AsTime(),
		}
		switch activity.Type {
		case security_report_model.ActivityLabelAdded, security_report_model.ActivityLabelRemoved:
			if label := labelMap[activity.RefID]; label != nil {
				apiActivity.Label = ToLabel(label, report.Repo, report.Repo.Owner)
			}
		case security_report_model.ActivityGuestAdded, security_report_model.ActivityGuestRemoved:
			apiActivity.Guest = ToUser(ctx, user_model.GetPossibleUserFromMap(activity.RefID, users), doer)
		case security_report_model.ActivityStateChanged:
			apiActivity.DuplicateOf = reportIndexes[activity.RefID]
		}
		result = append(result, apiActivity)
	}
	return result, nil
}
