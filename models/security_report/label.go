// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package security_report

import (
	"context"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"

	"xorm.io/builder"
)

// LabelLink assigns a repository or organization issue label to a report
type LabelLink struct {
	ID       int64 `xorm:"pk autoincr"`
	ReportID int64 `xorm:"UNIQUE(s) NOT NULL"`
	LabelID  int64 `xorm:"UNIQUE(s) INDEX NOT NULL"`
}

func init() {
	db.RegisterModel(new(LabelLink))
}

func (LabelLink) TableName() string {
	return "security_report_label"
}

func GetLabels(ctx context.Context, reportID int64) ([]*issues_model.Label, error) {
	var labels []*issues_model.Label
	err := db.GetEngine(ctx).Where(builder.In("id", builder.Select("label_id").From("security_report_label").Where(builder.Eq{"report_id": reportID}))).
		OrderBy("name").Find(&labels)
	return labels, err
}

func AddLabelLink(ctx context.Context, reportID, labelID int64) error {
	return db.Insert(ctx, &LabelLink{ReportID: reportID, LabelID: labelID})
}

func RemoveLabelLink(ctx context.Context, reportID, labelID int64) error {
	_, err := db.GetEngine(ctx).Where(builder.Eq{"report_id": reportID, "label_id": labelID}).Delete(new(LabelLink))
	return err
}

// DeleteLabelLinks keeps the links if the label still exists, which happens when a delete request named another owner's label
func DeleteLabelLinks(ctx context.Context, labelID int64) error {
	_, err := db.GetEngine(ctx).Where(builder.Eq{"label_id": labelID}).
		And(builder.NotIn("label_id", builder.Select("id").From("label").Where(builder.Eq{"id": labelID}))).
		Delete(new(LabelLink))
	return err
}

// DeleteForeignLabelLinks removes the labels of the previous owner after a repository transfer
func DeleteForeignLabelLinks(ctx context.Context, repoID, ownerID int64) error {
	foreign := builder.Select("id").From("label").Where(builder.Or(
		builder.Eq{"org_id": 0}.And(builder.Neq{"repo_id": repoID}),
		builder.Eq{"repo_id": 0}.And(builder.Neq{"org_id": ownerID}),
	))
	_, err := db.GetEngine(ctx).
		Where(builder.In("report_id", builder.Select("id").From("security_report").Where(builder.Eq{"repo_id": repoID}))).
		And(builder.In("label_id", foreign)).
		Delete(new(LabelLink))
	return err
}
