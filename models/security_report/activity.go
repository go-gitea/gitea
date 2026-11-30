// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package security_report

import (
	"context"

	"gitea.dev/models/db"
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
	ReportID  int64
	IsTriager bool
	Since     timeutil.TimeStamp
}

// ToConds hides internal comments and label changes from non-triagers, labels are triage metadata
func (opts FindActivitiesOptions) ToConds() builder.Cond {
	cond := builder.NewCond().And(builder.Eq{"report_id": opts.ReportID})
	if !opts.IsTriager {
		cond = cond.And(builder.Eq{"is_internal": false}, builder.NotIn("type", ActivityLabelAdded, ActivityLabelRemoved))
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
