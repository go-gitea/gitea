// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package security_report

import (
	"slices"
	"testing"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	security_report_model "gitea.dev/models/security_report"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	triagerPerms  = security_report_model.Permissions{CanView: true, CanComment: true, IsTriager: true}
	reporterPerms = security_report_model.Permissions{CanView: true, CanComment: true, IsReporter: true}
)

func prepareRepo(t *testing.T, cfg *repo_model.SecurityReportsConfig) *repo_model.Repository {
	require.NoError(t, unittest.PrepareTestDatabase())
	require.NoError(t, db.Insert(t.Context(), &repo_model.RepoUnit{RepoID: 1, Type: unit.TypeSecurityReports, Config: cfg}))
	return unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
}

func createReport(t *testing.T, repo *repo_model.Repository, reporterID int64) *security_report_model.Report {
	reporter := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: reporterID})
	report, err := CreateReport(t.Context(), reporter, repo, CreateOptions{Title: "XSS", Content: "PoC"})
	require.NoError(t, err)
	return report
}

func TestCreateReportGating(t *testing.T) {
	repo := prepareRepo(t, &repo_model.SecurityReportsConfig{MinAccountAgeDays: 7, MaxOpenPerReporter: 1})
	reporter := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	opts := CreateOptions{Title: "XSS", Content: "PoC"}

	newAccount := *reporter
	newAccount.CreatedUnix = timeutil.TimeStampNow()
	_, err := CreateReport(t.Context(), &newAccount, repo, opts)
	assert.ErrorAs(t, err, &ErrAccountTooNew{})

	report, err := CreateReport(t.Context(), reporter, repo, opts)
	require.NoError(t, err)
	_, err = CreateReport(t.Context(), reporter, repo, opts)
	assert.ErrorAs(t, err, &ErrTooManyOpenReports{})

	require.NoError(t, ChangeState(t.Context(), reporter, report, reporterPerms, security_report_model.StateNotApplicable, 0))
	_, err = CreateReport(t.Context(), reporter, repo, opts)
	assert.NoError(t, err, "closed reports do not count")
}

func TestDuplicateRules(t *testing.T) {
	repo := prepareRepo(t, &repo_model.SecurityReportsConfig{})
	ctx := t.Context()
	triager := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	reporter := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	withdrawn, tracked, first, second, third := createReport(t, repo, 4), createReport(t, repo, 2), createReport(t, repo, 5), createReport(t, repo, 8), createReport(t, repo, 10)
	toDuplicate := func(report, original *security_report_model.Report) error {
		return ChangeState(ctx, triager, report, triagerPerms, security_report_model.StateDuplicate, original.Index)
	}

	require.NoError(t, ChangeState(ctx, reporter, withdrawn, reporterPerms, security_report_model.StateNotApplicable, 0))
	assert.True(t, withdrawn.IsClosedByReporter())
	assert.ErrorIs(t, toDuplicate(second, withdrawn), util.ErrInvalidArgument, "self-closed reports cannot be originals")
	assert.ErrorIs(t, toDuplicate(first, second), util.ErrInvalidArgument, "the original must be older")
	assert.ErrorIs(t, toDuplicate(first, first), util.ErrInvalidArgument)
	assert.ErrorIs(t, ChangeState(ctx, triager, first, triagerPerms, security_report_model.StateSpam, first.Index), util.ErrInvalidArgument)

	require.NoError(t, toDuplicate(second, first))
	assert.Equal(t, first.ID, second.DuplicateOfID)
	firstReporter := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
	assert.ErrorIs(t, ChangeState(ctx, firstReporter, first, reporterPerms, security_report_model.StateNotApplicable, 0), util.ErrInvalidArgument, "only triagers close an original")
	assert.ErrorIs(t, toDuplicate(third, second), util.ErrInvalidArgument, "the original must not be a duplicate")

	require.NoError(t, ChangeState(ctx, triager, second, triagerPerms, security_report_model.StateNew, 0))
	assert.Zero(t, second.DuplicateOfID)
	assert.Zero(t, second.CloserID)

	assert.ErrorIs(t, ChangeState(ctx, reporter, first, reporterPerms, security_report_model.StateDuplicate, withdrawn.Index), util.ErrPermissionDenied, "reporters can only self-close")

	// a triager's verdict on a report they filed is no self-close
	require.NoError(t, ChangeState(ctx, triager, tracked, triagerPerms, security_report_model.StateTriaged, 0))
	require.NoError(t, ChangeState(ctx, triager, tracked, triagerPerms, security_report_model.StateResolved, 0))
	assert.False(t, tracked.IsClosedByReporter())
	candidates, err := security_report_model.FindDuplicateCandidates(ctx, third)
	require.NoError(t, err)
	assert.True(t, slices.ContainsFunc(candidates, func(r *security_report_model.Report) bool { return r.ID == tracked.ID }))
	assert.False(t, slices.ContainsFunc(candidates, func(r *security_report_model.Report) bool { return r.ID == withdrawn.ID }))
	require.NoError(t, toDuplicate(third, tracked))
}

func TestCommentsAndActivities(t *testing.T) {
	repo := prepareRepo(t, &repo_model.SecurityReportsConfig{})
	ctx := t.Context()
	triager := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	reporter := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	report := createReport(t, repo, reporter.ID)

	_, err := CreateComment(ctx, reporter, report, reporterPerms, "internal?", true)
	assert.ErrorIs(t, err, util.ErrPermissionDenied)
	_, err = CreateComment(ctx, reporter, report, reporterPerms, "more details", false)
	require.NoError(t, err)
	_, err = CreateComment(ctx, triager, report, triagerPerms, "looks valid", true)
	require.NoError(t, err)
	require.NoError(t, AddGuest(ctx, triager, report, triagerPerms, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})))

	require.NoError(t, UpdateReport(ctx, triager, report, triagerPerms, UpdateOptions{
		Title:    optional.Some("Stored XSS"),
		Severity: optional.Some(security_report_model.SeverityHigh),
		State:    optional.Some(security_report_model.StateTriaged),
	}))
	report = unittest.AssertExistsAndLoadBean(t, &security_report_model.Report{ID: report.ID})
	assert.Equal(t, "Stored XSS", report.Title)
	assert.Equal(t, "PoC", report.Content)

	activityTypes := func(perms security_report_model.Permissions) (types []string) {
		activities, err := db.Find[security_report_model.Activity](ctx, security_report_model.FindActivitiesOptions{ReportID: report.ID, Perms: perms})
		require.NoError(t, err)
		for _, activity := range activities {
			types = append(types, activity.Type.String()+":"+activity.NewValue)
		}
		return types
	}
	assert.Equal(t, []string{"comment:", "comment:", "guest_added:", "title_changed:Stored XSS", "severity_changed:high", "state_changed:triaged"}, activityTypes(triagerPerms))
	assert.Equal(t, []string{"comment:", "guest_added:", "title_changed:Stored XSS", "severity_changed:high", "state_changed:triaged"}, activityTypes(reporterPerms))
	assert.Equal(t, []string{"comment:", "title_changed:Stored XSS", "severity_changed:high", "state_changed:triaged"}, activityTypes(security_report_model.Permissions{CanView: true}), "readers of a disclosed report do not see guests")

	require.NoError(t, UpdateReport(ctx, triager, report, triagerPerms, UpdateOptions{
		State:    optional.Some(security_report_model.StateTriaged),
		Severity: optional.Some(security_report_model.SeverityCritical),
	}), "the current state is no change")
	assert.Equal(t, security_report_model.SeverityCritical, report.Severity)

	assert.ErrorIs(t, SetDisclosed(ctx, triager, report, triagerPerms, true), util.ErrInvalidArgument, "open reports cannot be disclosed")
	require.NoError(t, ChangeState(ctx, triager, report, triagerPerms, security_report_model.StateResolved, 0))
	stale := *report
	require.NoError(t, SetDisclosed(ctx, triager, report, triagerPerms, true))
	assert.ErrorIs(t, ChangeState(ctx, triager, &stale, triagerPerms, security_report_model.StateTriaged, 0), security_report_model.ErrReportChanged)
	assert.ErrorIs(t, ChangeState(ctx, triager, report, triagerPerms, security_report_model.StateTriaged, 0), util.ErrInvalidArgument, "undisclose before reopening")
}

func TestRemoveGuestsOnBlock(t *testing.T) {
	repo := prepareRepo(t, &repo_model.SecurityReportsConfig{})
	ctx := t.Context()
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	guest := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
	report := createReport(t, repo, 4)
	require.NoError(t, AddGuest(ctx, owner, report, triagerPerms, guest))

	require.NoError(t, RemoveGuestsOnBlock(ctx, owner, owner, guest))
	unittest.AssertNotExistsBean(t, &security_report_model.Guest{ReportID: report.ID, UserID: guest.ID})
	unittest.AssertExistsAndLoadBean(t, &security_report_model.Activity{ReportID: report.ID, PosterID: owner.ID, Type: security_report_model.ActivityGuestRemoved, RefID: guest.ID})
}
