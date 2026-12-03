// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"context"
	"fmt"

	security_report_model "gitea.dev/models/security_report"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	api "gitea.dev/modules/structs"
)

// ToSecurityReport adds labels and guests only for triagers
func ToSecurityReport(ctx context.Context, report *security_report_model.Report, isTriager bool, doer *user_model.User) (*api.SecurityReport, error) {
	if err := report.LoadReporter(ctx); err != nil {
		return nil, err
	}
	var original *security_report_model.Report
	if report.DuplicateOfID != 0 {
		var err error
		if original, err = security_report_model.GetReportByID(ctx, report.DuplicateOfID); err != nil {
			return nil, err
		}
	}
	result, err := toSecurityReport(ctx, report, original, doer)
	if err != nil || !isTriager {
		return result, err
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

// ToSecurityReportList leaves out labels and guests, like a report for a non-triager
func ToSecurityReportList(ctx context.Context, reports []*security_report_model.Report, doer *user_model.User) ([]*api.SecurityReport, error) {
	reporters, err := user_model.GetUsersMapByIDs(ctx, container.FilterSlice(reports, func(r *security_report_model.Report) (int64, bool) { return r.ReporterID, true }))
	if err != nil {
		return nil, err
	}
	originals, err := security_report_model.GetReportsByIDs(ctx, container.FilterSlice(reports, func(r *security_report_model.Report) (int64, bool) { return r.DuplicateOfID, r.DuplicateOfID != 0 }))
	if err != nil {
		return nil, err
	}
	result := make([]*api.SecurityReport, 0, len(reports))
	for _, report := range reports {
		report.Reporter = user_model.GetPossibleUserFromMap(report.ReporterID, reporters)
		apiReport, err := toSecurityReport(ctx, report, originals[report.DuplicateOfID], doer)
		if err != nil {
			return nil, err
		}
		result = append(result, apiReport)
	}
	return result, nil
}

func toSecurityReport(ctx context.Context, report, original *security_report_model.Report, doer *user_model.User) (*api.SecurityReport, error) {
	if err := report.LoadRepo(ctx); err != nil {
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
		Closed:           timeStampPtr(report.ClosedUnix),
		Disclosed:        timeStampPtr(report.DisclosedUnix),
	}
	if original != nil {
		result.DuplicateOf = &api.SecurityReportDuplicateOf{
			Number:  original.Index,
			State:   api.SecurityReportState(original.State.String()),
			Created: original.CreatedUnix.AsTime(),
		}
	}
	return result, nil
}

// ToSecurityReportActivities expects the activities of one report and leaves out rows of deleted or foreign labels
func ToSecurityReportActivities(ctx context.Context, report *security_report_model.Report, activities []*security_report_model.Activity, doer *user_model.User) ([]*api.SecurityReportActivity, error) {
	if err := report.LoadRepo(ctx); err != nil {
		return nil, err
	}
	if err := report.Repo.LoadOwner(ctx); err != nil {
		return nil, err
	}
	activities, refs, err := security_report_model.LoadActivityRefs(ctx, report.Repo, activities)
	if err != nil {
		return nil, err
	}
	if err := security_report_model.LoadActivityPosters(ctx, activities); err != nil {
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
			apiActivity.Label = ToLabel(refs.Labels[activity.RefID], report.Repo, report.Repo.Owner)
		case security_report_model.ActivityGuestAdded, security_report_model.ActivityGuestRemoved:
			apiActivity.Guest = ToUser(ctx, user_model.GetPossibleUserFromMap(activity.RefID, refs.Guests), doer)
		case security_report_model.ActivityStateChanged:
			if original := refs.Reports[activity.RefID]; original != nil {
				apiActivity.DuplicateOf = original.Index
			}
		}
		result = append(result, apiActivity)
	}
	return result, nil
}
