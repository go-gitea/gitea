// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package security_report

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	security_report_model "gitea.dev/models/security_report"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/modules/validation"
	"gitea.dev/services/audit"
	notify_service "gitea.dev/services/notify"
)

const (
	maxTitleLength       = 255
	maxAdvisoryURLLength = 1024
)

type ErrAccountTooNew struct {
	MinDays int
}

func (err ErrAccountTooNew) Error() string {
	return fmt.Sprintf("the account must be at least %d days old to report a vulnerability", err.MinDays)
}

func (err ErrAccountTooNew) Unwrap() error {
	return util.ErrPermissionDenied
}

type ErrTooManyOpenReports struct {
	Max int
}

func (err ErrTooManyOpenReports) Error() string {
	return fmt.Sprintf("a reporter can have at most %d open reports", err.Max)
}

func (err ErrTooManyOpenReports) Unwrap() error {
	return util.ErrPermissionDenied
}

func normalizeTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > maxTitleLength {
		return "", util.NewInvalidArgumentErrorf("title must be between 1 and %d characters", maxTitleLength)
	}
	return title, nil
}

type CreateOptions struct {
	Title    string
	Content  string
	Severity security_report_model.Severity
}

// CheckCanReport checks everything about the doer that blocks a new report, the caller checks read permission on the unit
func CheckCanReport(ctx context.Context, doer *user_model.User, repo *repo_model.Repository) error {
	if !doer.IsIndividual() {
		return util.NewPermissionDeniedErrorf("only individual users can report vulnerabilities")
	}
	ru, err := repo.GetUnit(ctx, unit.TypeSecurityReports)
	if err != nil {
		return err
	}
	if user_model.IsUserBlockedBy(ctx, doer, repo.OwnerID) {
		return user_model.ErrBlockedUser
	}
	cfg := ru.SecurityReportsConfig()
	if cfg.MinAccountAgeDays > 0 && time.Since(doer.CreatedUnix.AsTime()) < time.Duration(cfg.MinAccountAgeDays)*24*time.Hour {
		return ErrAccountTooNew{MinDays: cfg.MinAccountAgeDays}
	}
	if cfg.MaxOpenPerReporter > 0 {
		open, err := security_report_model.CountOpenReportsByReporter(ctx, repo.ID, doer.ID)
		if err != nil {
			return err
		} else if open >= int64(cfg.MaxOpenPerReporter) {
			return ErrTooManyOpenReports{Max: cfg.MaxOpenPerReporter}
		}
	}
	return nil
}

// CreateReport requires the caller to check read permission on the unit
func CreateReport(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, opts CreateOptions) (*security_report_model.Report, error) {
	title, err := normalizeTitle(opts.Title)
	if err != nil {
		return nil, err
	}
	content := strings.TrimRight(opts.Content, " \t\r\n") // keeps an indented code block at the start
	if strings.TrimSpace(content) == "" {
		return nil, util.NewInvalidArgumentErrorf("the report must not be empty")
	}
	if err := CheckCanReport(ctx, doer, repo); err != nil {
		return nil, err
	}

	report := &security_report_model.Report{
		RepoID: repo.ID, Repo: repo, ReporterID: doer.ID, Reporter: doer, Title: title, Content: content, Severity: opts.Severity,
	}
	if err := security_report_model.CreateReport(ctx, report); err != nil {
		return nil, err
	}
	notify_service.NewSecurityReport(ctx, doer, report)
	return report, nil
}

type UpdateOptions struct {
	Title       optional.Option[string]
	Severity    optional.Option[security_report_model.Severity]
	AdvisoryURL optional.Option[string]
	State       optional.Option[security_report_model.State]
	DuplicateOf int64 // index of the original, only with StateDuplicate
}

func (opts UpdateOptions) isSelfClose() bool {
	return !opts.Title.Has() && !opts.Severity.Has() && !opts.AdvisoryURL.Has() &&
		opts.State.Has() && opts.State.Value() == security_report_model.StateNotApplicable
}

func ChangeState(ctx context.Context, doer *user_model.User, report *security_report_model.Report, perms security_report_model.Permissions, state security_report_model.State, duplicateOf int64) error {
	return UpdateReport(ctx, doer, report, perms, UpdateOptions{State: optional.Some(state), DuplicateOf: duplicateOf})
}

// UpdateReport writes one activity row per changed field, the content is never changed
func UpdateReport(ctx context.Context, doer *user_model.User, report *security_report_model.Report, perms security_report_model.Permissions, opts UpdateOptions) error {
	if !perms.IsTriager && !(perms.IsReporter && opts.isSelfClose() && report.State.CanSelfClose()) {
		return util.NewPermissionDeniedErrorf("reporters can only close their untriaged reports as not applicable")
	}
	if err := report.LoadRepo(ctx); err != nil {
		return err
	}

	updated := *report
	var cols []string
	var activities []*security_report_model.Activity
	record := func(col string, activityType security_report_model.ActivityType, oldValue, newValue string) {
		cols = append(cols, col)
		activities = append(activities, &security_report_model.Activity{
			ReportID: report.ID, PosterID: doer.ID, Type: activityType, OldValue: oldValue, NewValue: newValue,
		})
	}
	if opts.Title.Has() {
		title, err := normalizeTitle(opts.Title.Value())
		if err != nil {
			return err
		}
		if title != report.Title {
			updated.Title = title
			record("title", security_report_model.ActivityTitleChanged, report.Title, title)
		}
	}
	if opts.Severity.Has() && opts.Severity.Value() != report.Severity {
		updated.Severity = opts.Severity.Value()
		record("severity", security_report_model.ActivitySeverityChanged, report.Severity.String(), updated.Severity.String())
	}
	if opts.AdvisoryURL.Has() {
		advisoryURL := strings.TrimSpace(opts.AdvisoryURL.Value())
		if advisoryURL != "" && (len(advisoryURL) > maxAdvisoryURLLength || !validation.IsValidURL(advisoryURL)) {
			return util.NewInvalidArgumentErrorf("invalid advisory URL")
		}
		if advisoryURL != report.AdvisoryURL {
			updated.AdvisoryURL = advisoryURL
			record("advisory_url", security_report_model.ActivityAdvisoryURLChanged, report.AdvisoryURL, advisoryURL)
		}
	}
	if opts.State.Has() && opts.State.Value() == report.State {
		unchanged, err := isSameOriginal(ctx, report, opts.DuplicateOf)
		if err != nil {
			return err
		} else if unchanged {
			opts.State, opts.DuplicateOf = optional.None[security_report_model.State](), 0
		}
	}
	var original *security_report_model.Report
	if opts.State.Has() {
		if err := validateStateChange(report, opts.State.Value(), opts.DuplicateOf); err != nil {
			return err
		}
		if opts.DuplicateOf != 0 {
			var err error
			if original, err = getOriginal(ctx, report, opts.DuplicateOf); err != nil {
				return err
			}
		}
		applyState(&updated, doer, opts.State.Value(), original)
		record("state", security_report_model.ActivityStateChanged, report.State.String(), updated.State.String())
		activities[len(activities)-1].RefID = updated.DuplicateOfID
		cols = append(cols, "closed_unix", "closer_id", "duplicate_of_id")
	} else if opts.DuplicateOf != 0 {
		return util.NewInvalidArgumentErrorf("the original can only be set when closing as duplicate")
	}
	if len(activities) == 0 {
		return nil
	}

	err := db.WithTx(ctx, func(ctx context.Context) error {
		// a duplicate must not point to a duplicate or to a report its reporter closed
		if original != nil || !perms.IsTriager {
			if has, err := security_report_model.HasDuplicates(ctx, report.ID); err != nil {
				return err
			} else if has && original != nil {
				return util.NewInvalidArgumentErrorf("a report with duplicates cannot be a duplicate itself")
			} else if has {
				return util.NewInvalidArgumentErrorf("a report with duplicates can only be closed by a triager")
			}
		}
		if err := security_report_model.UpdateReportCols(ctx, &updated, report, cols...); err != nil {
			return err
		}
		for _, activity := range activities {
			if err := security_report_model.InsertActivity(ctx, activity); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	oldState := report.State
	*report = updated
	if opts.State.Has() {
		notify_service.SecurityReportStateChanged(ctx, doer, report, oldState)
	}
	return nil
}

func validateStateChange(report *security_report_model.Report, target security_report_model.State, duplicateOf int64) error {
	if !report.State.CanTransitionTo(target) {
		return util.NewInvalidArgumentErrorf("cannot change the state from %s to %s", report.State, target)
	}
	if report.IsDisclosed() && !target.IsClosed() {
		return util.NewInvalidArgumentErrorf("a disclosed report must be undisclosed before it is reopened")
	}
	if (target == security_report_model.StateDuplicate) != (duplicateOf != 0) {
		return util.NewInvalidArgumentErrorf("duplicates and only duplicates need the original report")
	}
	return nil
}

// isSameOriginal makes setting the current state a no-op, a duplicate only if the original is the same too
func isSameOriginal(ctx context.Context, report *security_report_model.Report, duplicateOf int64) (bool, error) {
	if report.State != security_report_model.StateDuplicate {
		return duplicateOf == 0, nil
	}
	original, err := security_report_model.GetReportByIndex(ctx, report.RepoID, duplicateOf)
	if errors.Is(err, util.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return original.ID == report.DuplicateOfID, nil
}

func getOriginal(ctx context.Context, report *security_report_model.Report, duplicateOf int64) (*security_report_model.Report, error) {
	original, err := security_report_model.GetReportByIndex(ctx, report.RepoID, duplicateOf)
	if errors.Is(err, util.ErrNotExist) {
		return nil, util.NewInvalidArgumentErrorf("the original report #%d does not exist", duplicateOf)
	} else if err != nil {
		return nil, err
	}
	switch {
	case original.Index >= report.Index:
		return nil, util.NewInvalidArgumentErrorf("the original must be reported before the duplicate")
	case original.State == security_report_model.StateDuplicate:
		return nil, util.NewInvalidArgumentErrorf("the original is a duplicate itself")
	case original.IsClosedByReporter():
		return nil, util.NewInvalidArgumentErrorf("the original was closed by its reporter")
	}
	return original, nil
}

func applyState(report *security_report_model.Report, doer *user_model.User, state security_report_model.State, original *security_report_model.Report) {
	report.State, report.DuplicateOfID = state, 0
	if original != nil {
		report.DuplicateOfID = original.ID
	}
	if state.IsClosed() {
		report.ClosedUnix, report.CloserID = timeutil.TimeStampNow(), doer.ID
	} else {
		report.ClosedUnix, report.CloserID = 0, 0
	}
}

// SetDisclosed lets everyone with read access see a closed report and its non-internal timeline
func SetDisclosed(ctx context.Context, doer *user_model.User, report *security_report_model.Report, perms security_report_model.Permissions, disclosed bool) error {
	if !perms.IsTriager {
		return util.NewPermissionDeniedErrorf("only triagers can disclose reports")
	}
	if !report.State.IsClosed() {
		return util.NewInvalidArgumentErrorf("only closed reports can be disclosed")
	}
	if report.IsDisclosed() == disclosed {
		return nil
	}
	if err := report.LoadRepo(ctx); err != nil {
		return err
	}
	updated := *report
	updated.DisclosedUnix = util.Iif(disclosed, timeutil.TimeStampNow(), 0)
	activity := &security_report_model.Activity{
		ReportID: report.ID, PosterID: doer.ID,
		Type: util.Iif(disclosed, security_report_model.ActivityDisclosed, security_report_model.ActivityUndisclosed),
	}
	err := db.WithTx(ctx, func(ctx context.Context) error {
		if err := security_report_model.UpdateReportCols(ctx, &updated, report, "disclosed_unix"); err != nil {
			return err
		}
		return security_report_model.InsertActivity(ctx, activity)
	})
	if err != nil {
		return err
	}
	*report = updated
	if disclosed {
		audit.RecordAs(ctx, doer, audit_model.SecurityReportDisclose, report.Repo, "report", reportRef(report))
		notify_service.SecurityReportDisclosed(ctx, doer, report)
	} else {
		audit.RecordAs(ctx, doer, audit_model.SecurityReportUndisclose, report.Repo, "report", reportRef(report))
		notify_service.SecurityReportUndisclosed(ctx, doer, report)
	}
	return nil
}

func reportRef(report *security_report_model.Report) string {
	return "#" + strconv.FormatInt(report.Index, 10)
}
