// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package security_report

import (
	"context"

	"gitea.dev/models/db"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/timeutil"

	"xorm.io/builder"
)

// Guest is a user invited to a single report, they still need read access to the unit
type Guest struct {
	ID          int64              `xorm:"pk autoincr"`
	ReportID    int64              `xorm:"UNIQUE(s) NOT NULL"`
	UserID      int64              `xorm:"UNIQUE(s) INDEX NOT NULL"`
	DoerID      int64              `xorm:"NOT NULL"`
	CreatedUnix timeutil.TimeStamp `xorm:"created"`
}

func init() {
	db.RegisterModel(new(Guest))
}

func (Guest) TableName() string {
	return "security_report_guest"
}

func IsGuest(ctx context.Context, reportID, userID int64) (bool, error) {
	return db.GetEngine(ctx).Where(builder.Eq{"report_id": reportID, "user_id": userID}).Exist(new(Guest))
}

func GetGuests(ctx context.Context, reportID int64) ([]*user_model.User, error) {
	var users []*user_model.User
	err := db.GetEngine(ctx).Where(builder.In("id", builder.Select("user_id").From("security_report_guest").Where(builder.Eq{"report_id": reportID}))).
		OrderBy("name").Find(&users)
	return users, err
}

// AddGuest returns false if the user already is a guest
func AddGuest(ctx context.Context, guest *Guest) (bool, error) {
	if has, err := IsGuest(ctx, guest.ReportID, guest.UserID); err != nil || has {
		return false, err
	}
	return true, db.Insert(ctx, guest)
}

// RemoveGuest returns false if the user was no guest
func RemoveGuest(ctx context.Context, reportID, userID int64) (bool, error) {
	affected, err := db.GetEngine(ctx).Where(builder.Eq{"report_id": reportID, "user_id": userID}).Delete(new(Guest))
	return affected > 0, err
}

// FindReportsWithGuestOfBlocker returns the reports of the blocker and of the blocker's repositories that the blockee is a guest on
func FindReportsWithGuestOfBlocker(ctx context.Context, blockerID, blockeeID int64) ([]*Report, error) {
	var reports []*Report
	err := db.GetEngine(ctx).Where(builder.Or(
		builder.Eq{"reporter_id": blockerID},
		builder.In("repo_id", builder.Select("id").From("repository").Where(builder.Eq{"owner_id": blockerID})),
	).And(builder.In("id", builder.Select("report_id").From("security_report_guest").Where(builder.Eq{"user_id": blockeeID})))).Find(&reports)
	return reports, err
}
