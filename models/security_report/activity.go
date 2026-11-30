// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package security_report

import (
	"context"
	"slices"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/timeutil"

	"xorm.io/builder"
)

type ActivityType int

const (
	ActivityComment ActivityType = iota + 1
	ActivityStateChanged
	ActivityTitleChanged
	ActivitySeverityChanged
	ActivityLabelAdded
	ActivityLabelRemoved
	ActivityGuestAdded
	ActivityGuestRemoved
	ActivityDisclosed
	ActivityUndisclosed
	ActivityAdvisoryURLChanged
)

var activityTypeNames = map[ActivityType]string{
	ActivityComment:            "comment",
	ActivityStateChanged:       "state_changed",
	ActivityTitleChanged:       "title_changed",
	ActivitySeverityChanged:    "severity_changed",
	ActivityLabelAdded:         "label_added",
	ActivityLabelRemoved:       "label_removed",
	ActivityGuestAdded:         "guest_added",
	ActivityGuestRemoved:       "guest_removed",
	ActivityDisclosed:          "disclosed",
	ActivityUndisclosed:        "undisclosed",
	ActivityAdvisoryURLChanged: "advisory_url_changed",
}

func (t ActivityType) String() string {
	return activityTypeNames[t]
}

// Activity is an append-only row of the report timeline, there is no update or delete
type Activity struct {
	ID          int64              `xorm:"pk autoincr"`
	ReportID    int64              `xorm:"INDEX NOT NULL"`
	PosterID    int64              `xorm:"NOT NULL"`
	Poster      *user_model.User   `xorm:"-"`
	Type        ActivityType       `xorm:"NOT NULL"`
	IsInternal  bool               `xorm:"NOT NULL DEFAULT false"`
	Content     string             `xorm:"LONGTEXT"`
	OldValue    string             `xorm:"VARCHAR(1024)"`
	NewValue    string             `xorm:"VARCHAR(1024)"`
	RefID       int64              `xorm:"NOT NULL DEFAULT 0"`
	CreatedUnix timeutil.TimeStamp `xorm:"INDEX created"`
}

func init() {
	db.RegisterModel(new(Activity))
}

func (Activity) TableName() string {
	return "security_report_activity"
}

func InsertActivity(ctx context.Context, activity *Activity) error {
	return db.Insert(ctx, activity)
}

type FindActivitiesOptions struct {
	db.ListOptions
	ReportID int64
	Perms    Permissions
	Since    timeutil.TimeStamp
}

// ToConds hides internal comments and labels from non-triagers, and guests from readers of a disclosed report like the guest list does
func (opts FindActivitiesOptions) ToConds() builder.Cond {
	cond := builder.NewCond().And(builder.Eq{"report_id": opts.ReportID})
	if !opts.Perms.IsTriager {
		cond = cond.And(builder.Eq{"is_internal": false}, builder.NotIn("type", ActivityLabelAdded, ActivityLabelRemoved))
	}
	if !opts.Perms.CanComment {
		cond = cond.And(builder.NotIn("type", ActivityGuestAdded, ActivityGuestRemoved))
	}
	if opts.Since > 0 {
		cond = cond.And(builder.Gte{"created_unix": opts.Since})
	}
	return cond
}

func (opts FindActivitiesOptions) ToOrders() string {
	return "created_unix, id"
}

// GetParticipantIDs returns the reporter, the guests and everyone who acted on the report
func GetParticipantIDs(ctx context.Context, report *Report) (container.Set[int64], error) {
	var ids []int64
	if err := db.GetEngine(ctx).Table("security_report_activity").Where(builder.Eq{"report_id": report.ID}).Distinct("poster_id").Find(&ids); err != nil {
		return nil, err
	}
	var guestIDs []int64
	if err := db.GetEngine(ctx).Table("security_report_guest").Where(builder.Eq{"report_id": report.ID}).Cols("user_id").Find(&guestIDs); err != nil {
		return nil, err
	}
	participants := container.SetOf(append(ids, guestIDs...)...)
	participants.Add(report.ReporterID)
	return participants, nil
}

func LoadActivityPosters(ctx context.Context, activities []*Activity) error {
	posterIDs := container.FilterSlice(activities, func(activity *Activity) (int64, bool) { return activity.PosterID, true })
	posters, err := user_model.GetUsersMapByIDs(ctx, posterIDs)
	if err != nil {
		return err
	}
	for _, activity := range activities {
		activity.Poster = user_model.GetPossibleUserFromMap(activity.PosterID, posters)
	}
	return nil
}

// ActivityRefs are the labels, guests and reports that activities point to
type ActivityRefs struct {
	Labels  map[int64]*issues_model.Label
	Guests  map[int64]*user_model.User
	Reports map[int64]*Report
}

// LoadActivityRefs drops the label rows of deleted labels and of a previous owner's labels, like issues drop their label comments
func LoadActivityRefs(ctx context.Context, repo *repo_model.Repository, activities []*Activity, reportIDs ...int64) ([]*Activity, *ActivityRefs, error) {
	labelIDs, guestIDs := make(container.Set[int64]), make(container.Set[int64])
	for _, activity := range activities {
		switch activity.Type {
		case ActivityLabelAdded, ActivityLabelRemoved:
			labelIDs.Add(activity.RefID)
		case ActivityGuestAdded, ActivityGuestRemoved:
			guestIDs.Add(activity.RefID)
		case ActivityStateChanged:
			if activity.RefID != 0 {
				reportIDs = append(reportIDs, activity.RefID)
			}
		}
	}
	labels, err := issues_model.GetLabelsByIDs(ctx, labelIDs.Values())
	if err != nil {
		return nil, nil, err
	}
	refs := &ActivityRefs{Labels: make(map[int64]*issues_model.Label, len(labels))}
	for _, label := range labels {
		if label.RepoID == repo.ID || label.OrgID == repo.OwnerID {
			refs.Labels[label.ID] = label
		}
	}
	if refs.Guests, err = user_model.GetUsersMapByIDs(ctx, guestIDs.Values()); err != nil {
		return nil, nil, err
	}
	if refs.Reports, err = GetReportsByIDs(ctx, reportIDs); err != nil {
		return nil, nil, err
	}
	activities = slices.DeleteFunc(activities, func(activity *Activity) bool {
		return (activity.Type == ActivityLabelAdded || activity.Type == ActivityLabelRemoved) && refs.Labels[activity.RefID] == nil
	})
	return activities, refs, nil
}
