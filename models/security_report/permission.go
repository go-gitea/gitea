// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package security_report

import (
	"context"

	access_model "gitea.dev/models/perm/access"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"

	"xorm.io/builder"
)

// Viewer holds the unit permission of the doer, a nil doer only sees disclosed reports
type Viewer struct {
	Doer      *user_model.User
	CanRead   bool
	IsTriager bool
}

func NewViewer(doer *user_model.User, perm access_model.Permission) Viewer {
	// public-only tokens and system doers like Actions get the public view even with write access
	if doer != nil && (doer.ID <= 0 || user_model.IsPublicOnlyDoer(doer)) {
		doer = nil
	}
	return Viewer{
		Doer:      doer,
		CanRead:   perm.CanRead(unit.TypeSecurityReports),
		IsTriager: doer != nil && perm.CanWrite(unit.TypeSecurityReports),
	}
}

// VisibleCond is the only definition of which reports a viewer sees, Permissions must match it
func (v Viewer) VisibleCond(repoID int64) builder.Cond {
	cond := builder.Eq{"security_report.repo_id": repoID}
	switch {
	case !v.CanRead:
		return builder.Expr("1=0")
	case v.IsTriager:
		return cond
	case v.Doer == nil:
		return cond.And(builder.Gt{"security_report.disclosed_unix": 0})
	}
	return cond.And(builder.Or(
		builder.Eq{"security_report.reporter_id": v.Doer.ID},
		builder.Gt{"security_report.disclosed_unix": 0},
		builder.In("security_report.id", builder.Select("report_id").From("security_report_guest").Where(builder.Eq{"user_id": v.Doer.ID})),
	))
}

type Permissions struct {
	CanView    bool
	CanComment bool
	IsTriager  bool
	IsReporter bool
}

func (v Viewer) Permissions(ctx context.Context, report *Report) (Permissions, error) {
	if !v.CanRead {
		return Permissions{}, nil
	}
	if v.IsTriager {
		return Permissions{CanView: true, CanComment: true, IsTriager: true, IsReporter: report.ReporterID == v.Doer.ID}, nil
	}
	if v.Doer == nil {
		return Permissions{CanView: report.IsDisclosed()}, nil
	}
	participates := report.ReporterID == v.Doer.ID
	if !participates {
		var err error
		if participates, err = IsGuest(ctx, report.ID, v.Doer.ID); err != nil {
			return Permissions{}, err
		}
	}
	return Permissions{
		CanView:    participates || report.IsDisclosed(),
		CanComment: participates,
		IsReporter: report.ReporterID == v.Doer.ID,
	}, nil
}

// GetReport returns ErrReportNotExist also if the viewer cannot see the report
func (v Viewer) GetReport(ctx context.Context, repoID, index int64) (*Report, Permissions, error) {
	report, err := GetReportByIndex(ctx, repoID, index)
	if err != nil {
		return nil, Permissions{}, err
	}
	perms, err := v.Permissions(ctx, report)
	if err != nil {
		return nil, Permissions{}, err
	} else if !perms.CanView {
		return nil, Permissions{}, ErrReportNotExist{RepoID: repoID, Index: index}
	}
	return report, perms, nil
}

// UserPermissions rechecks a user who may have lost access since an event, for example before sending a mail
func UserPermissions(ctx context.Context, user *user_model.User, report *Report) (Permissions, error) {
	if err := report.LoadRepo(ctx); err != nil {
		return Permissions{}, err
	}
	perm, err := access_model.GetIndividualUserRepoPermission(ctx, report.Repo, user)
	if err != nil {
		return Permissions{}, err
	}
	return NewViewer(user, perm).Permissions(ctx, report)
}
