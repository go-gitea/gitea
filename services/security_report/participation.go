// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package security_report

import (
	"context"
	"slices"
	"strings"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	security_report_model "gitea.dev/models/security_report"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
	notify_service "gitea.dev/services/notify"
)

const maxLabels = 50

// CreateComment appends a comment, comments cannot be edited or deleted
func CreateComment(ctx context.Context, doer *user_model.User, report *security_report_model.Report, perms security_report_model.Permissions, content string, isInternal bool) (*security_report_model.Activity, error) {
	if !perms.CanComment {
		return nil, util.NewPermissionDeniedErrorf("only participants can comment")
	}
	if isInternal && !perms.IsTriager {
		return nil, util.NewPermissionDeniedErrorf("only triagers can write internal comments")
	}
	content = strings.TrimRight(content, " \t\r\n")
	if strings.TrimSpace(content) == "" {
		return nil, util.NewInvalidArgumentErrorf("comment must not be empty")
	}
	if err := report.LoadRepo(ctx); err != nil {
		return nil, err
	}
	if !perms.IsTriager && user_model.IsUserBlockedBy(ctx, doer, report.Repo.OwnerID, report.ReporterID) {
		return nil, user_model.ErrBlockedUser
	}
	comment := &security_report_model.Activity{
		ReportID: report.ID, PosterID: doer.ID, Poster: doer, Type: security_report_model.ActivityComment, IsInternal: isInternal, Content: content,
	}
	if err := security_report_model.InsertActivity(ctx, comment); err != nil {
		return nil, err
	}
	notify_service.SecurityReportCommented(ctx, doer, report, comment)
	return comment, nil
}

// AddGuest invites a user who can already read the unit, a guest sees the report like its reporter
func AddGuest(ctx context.Context, doer *user_model.User, report *security_report_model.Report, perms security_report_model.Permissions, guest *user_model.User) error {
	if !perms.IsTriager {
		return util.NewPermissionDeniedErrorf("only triagers can invite guests")
	}
	if !guest.IsIndividual() || guest.ID == report.ReporterID {
		return util.NewInvalidArgumentErrorf("only individual users other than the reporter can be guests")
	}
	if err := report.LoadRepo(ctx); err != nil {
		return err
	}
	if user_model.IsUserBlockedBy(ctx, guest, report.Repo.OwnerID, report.ReporterID) {
		return user_model.ErrBlockedUser
	}
	perm, err := access_model.GetIndividualUserRepoPermission(ctx, report.Repo, guest)
	if err != nil {
		return err
	} else if !perm.CanRead(unit.TypeSecurityReports) {
		return util.NewInvalidArgumentErrorf("%s cannot read the security reports of this repository", guest.Name)
	}
	added, err := db.WithTx2(ctx, func(ctx context.Context) (bool, error) {
		added, err := security_report_model.AddGuest(ctx, &security_report_model.Guest{ReportID: report.ID, UserID: guest.ID, DoerID: doer.ID})
		if err != nil || !added {
			return false, err
		}
		return true, security_report_model.InsertActivity(ctx, &security_report_model.Activity{
			ReportID: report.ID, PosterID: doer.ID, Type: security_report_model.ActivityGuestAdded, RefID: guest.ID,
		})
	})
	if added {
		audit.RecordAs(ctx, doer, audit_model.SecurityReportGuestAdd, report.Repo, "report", reportRef(report), "guest", guest.Name)
	}
	return err
}

func RemoveGuest(ctx context.Context, doer *user_model.User, report *security_report_model.Report, perms security_report_model.Permissions, guest *user_model.User) error {
	if !perms.IsTriager {
		return util.NewPermissionDeniedErrorf("only triagers can remove guests")
	}
	return removeGuest(ctx, doer, report, guest)
}

// RemoveGuestsOnBlock removes the blockee from the reports of the blocker and of the blocker's repositories
func RemoveGuestsOnBlock(ctx context.Context, doer, blocker, blockee *user_model.User) error {
	reports, err := security_report_model.FindReportsWithGuestOfBlocker(ctx, blocker.ID, blockee.ID)
	if err != nil {
		return err
	}
	for _, report := range reports {
		if err := removeGuest(ctx, doer, report, blockee); err != nil {
			return err
		}
	}
	return nil
}

func removeGuest(ctx context.Context, doer *user_model.User, report *security_report_model.Report, guest *user_model.User) error {
	if err := report.LoadRepo(ctx); err != nil {
		return err
	}
	removed, err := db.WithTx2(ctx, func(ctx context.Context) (bool, error) {
		removed, err := security_report_model.RemoveGuest(ctx, report.ID, guest.ID)
		if err != nil || !removed {
			return false, err
		}
		return true, security_report_model.InsertActivity(ctx, &security_report_model.Activity{
			ReportID: report.ID, PosterID: doer.ID, Type: security_report_model.ActivityGuestRemoved, RefID: guest.ID,
		})
	})
	if removed {
		audit.RecordAs(ctx, doer, audit_model.SecurityReportGuestRemove, report.Repo, "report", reportRef(report), "guest", guest.Name)
	}
	return err
}

// RepoAndOrgLabels are the labels a report of the repository can have
func RepoAndOrgLabels(ctx context.Context, repo *repo_model.Repository) ([]*issues_model.Label, error) {
	if err := repo.LoadOwner(ctx); err != nil {
		return nil, err
	}
	labels, err := issues_model.GetLabelsByRepoID(ctx, repo.ID, "", db.ListOptions{})
	if err != nil || !repo.Owner.IsOrganization() {
		return labels, err
	}
	orgLabels, err := issues_model.GetLabelsByOrgID(ctx, repo.OwnerID, "", db.ListOptions{})
	return append(labels, orgLabels...), err
}

// ReplaceLabels writes one activity row per added or removed label
func ReplaceLabels(ctx context.Context, doer *user_model.User, report *security_report_model.Report, perms security_report_model.Permissions, labelIDs []int64) error {
	if !perms.IsTriager {
		return util.NewPermissionDeniedErrorf("only triagers can change labels")
	}
	wanted := container.SetOf(labelIDs...)
	if len(wanted) > maxLabels {
		return util.NewInvalidArgumentErrorf("at most %d labels are allowed", maxLabels)
	}
	if err := report.LoadRepo(ctx); err != nil {
		return err
	}
	current, err := security_report_model.GetLabels(ctx, report.ID)
	if err != nil {
		return err
	}
	labels, err := RepoAndOrgLabels(ctx, report.Repo)
	if err != nil {
		return err
	}
	labels = slices.DeleteFunc(labels, func(label *issues_model.Label) bool { return !wanted.Contains(label.ID) })
	if len(labels) != len(wanted) {
		return util.NewInvalidArgumentErrorf("unknown label")
	}
	scopes := make(container.Set[string])
	for _, label := range labels {
		if scope := label.ExclusiveScope(); scope != "" && !scopes.Add(scope) {
			return util.NewInvalidArgumentErrorf("only one label of the scope %q is allowed", scope)
		}
	}
	return db.WithTx(ctx, func(ctx context.Context) error {
		for _, label := range current {
			if wanted.Contains(label.ID) {
				continue
			}
			if err := security_report_model.RemoveLabelLink(ctx, report.ID, label.ID); err != nil {
				return err
			}
			if err := security_report_model.InsertActivity(ctx, &security_report_model.Activity{
				ReportID: report.ID, PosterID: doer.ID, Type: security_report_model.ActivityLabelRemoved, RefID: label.ID,
			}); err != nil {
				return err
			}
		}
		for _, label := range labels {
			if slices.ContainsFunc(current, func(l *issues_model.Label) bool { return l.ID == label.ID }) {
				continue
			}
			if err := security_report_model.AddLabelLink(ctx, report.ID, label.ID); err != nil {
				return err
			}
			if err := security_report_model.InsertActivity(ctx, &security_report_model.Activity{
				ReportID: report.ID, PosterID: doer.ID, Type: security_report_model.ActivityLabelAdded, RefID: label.ID,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}
