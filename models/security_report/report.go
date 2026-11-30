// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package security_report

import (
	"context"
	"fmt"
	"slices"
	"uuid"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

type State int

const (
	StateNew State = iota + 1
	StateNeedsMoreInfo
	StateTriaged
	StateResolved
	StateInformative
	StateNotApplicable
	StateDuplicate
	StateSpam
)

var stateNames = map[State]string{
	StateNew:           "new",
	StateNeedsMoreInfo: "needs_more_info",
	StateTriaged:       "triaged",
	StateResolved:      "resolved",
	StateInformative:   "informative",
	StateNotApplicable: "not_applicable",
	StateDuplicate:     "duplicate",
	StateSpam:          "spam",
}

func (s State) String() string {
	return stateNames[s]
}

func ParseState(name string) State {
	for state, stateName := range stateNames {
		if stateName == name {
			return state
		}
	}
	return 0
}

// IsClosed is true for the verdicts
func (s State) IsClosed() bool {
	return s >= StateResolved
}

var openStates = []State{StateNew, StateNeedsMoreInfo, StateTriaged}

var closedStates = []State{StateResolved, StateInformative, StateNotApplicable, StateDuplicate, StateSpam}

var transitions = map[State][]State{
	StateNew:           {StateNeedsMoreInfo, StateTriaged, StateInformative, StateNotApplicable, StateDuplicate, StateSpam},
	StateNeedsMoreInfo: {StateNew, StateTriaged, StateInformative, StateNotApplicable, StateDuplicate, StateSpam},
	StateTriaged:       {StateResolved, StateInformative, StateNotApplicable, StateDuplicate},
	StateResolved:      {StateTriaged},
	StateInformative:   {StateNew, StateTriaged},
	StateNotApplicable: {StateNew, StateTriaged},
	StateDuplicate:     {StateNew, StateTriaged},
	StateSpam:          {StateNew, StateTriaged},
}

func (s State) CanTransitionTo(target State) bool {
	return slices.Contains(transitions[s], target)
}

// CanSelfClose is the only transition of a reporter without triage permission
func (s State) CanSelfClose() bool {
	return s == StateNew || s == StateNeedsMoreInfo
}

type Severity int

const (
	SeverityNone Severity = iota
	SeverityLow
	SeverityMedium
	SeverityHigh
	SeverityCritical
)

var severityNames = map[Severity]string{
	SeverityLow:      "low",
	SeverityMedium:   "medium",
	SeverityHigh:     "high",
	SeverityCritical: "critical",
}

func (s Severity) String() string {
	return severityNames[s]
}

// ParseSeverity returns false for unknown names, an empty name is SeverityNone
func ParseSeverity(name string) (Severity, bool) {
	if name == "" {
		return SeverityNone, true
	}
	for severity, severityName := range severityNames {
		if severityName == name {
			return severity, true
		}
	}
	return SeverityNone, false
}

type ErrReportNotExist struct {
	RepoID int64
	Index  int64
}

func (err ErrReportNotExist) Error() string {
	return fmt.Sprintf("security report does not exist [repo_id: %d, index: %d]", err.RepoID, err.Index)
}

func (err ErrReportNotExist) Unwrap() error {
	return util.ErrNotExist
}

// Report is a private vulnerability report, its title and content are immutable apart from a logged retitle
type Report struct {
	ID            int64                  `xorm:"pk autoincr"`
	UUID          string                 `xorm:"VARCHAR(36) UNIQUE NOT NULL"`
	RepoID        int64                  `xorm:"UNIQUE(repo_index) NOT NULL"`
	Repo          *repo_model.Repository `xorm:"-"`
	Index         int64                  `xorm:"UNIQUE(repo_index) NOT NULL"`
	ReporterID    int64                  `xorm:"INDEX NOT NULL"`
	Reporter      *user_model.User       `xorm:"-"`
	Title         string                 `xorm:"VARCHAR(255) NOT NULL"`
	Content       string                 `xorm:"LONGTEXT"`
	Severity      Severity               `xorm:"NOT NULL DEFAULT 0"`
	State         State                  `xorm:"INDEX NOT NULL"`
	DuplicateOfID int64                  `xorm:"INDEX NOT NULL DEFAULT 0"`
	CloserID      int64                  `xorm:"NOT NULL DEFAULT 0"`
	AdvisoryURL   string                 `xorm:"VARCHAR(1024)"`
	DisclosedUnix timeutil.TimeStamp     `xorm:"INDEX NOT NULL DEFAULT 0"`
	ClosedUnix    timeutil.TimeStamp     `xorm:"NOT NULL DEFAULT 0"`
	CreatedUnix   timeutil.TimeStamp     `xorm:"INDEX created"`
	UpdatedUnix   timeutil.TimeStamp     `xorm:"updated"`
}

type ReportIndex db.ResourceIndex

func init() {
	db.RegisterModel(new(Report))
	db.RegisterModel(new(ReportIndex))
}

func (Report) TableName() string {
	return "security_report"
}

func (ReportIndex) TableName() string {
	return "security_report_index"
}

const resourceIndexTable = "security_report_index"

func (r *Report) IsDisclosed() bool {
	return r.DisclosedUnix > 0
}

func (r *Report) IsClosedByReporter() bool {
	return r.State.IsClosed() && r.CloserID == r.ReporterID
}

func (r *Report) LoadRepo(ctx context.Context) (err error) {
	if r.Repo == nil {
		r.Repo, err = repo_model.GetRepositoryByID(ctx, r.RepoID)
	}
	return err
}

func (r *Report) LoadReporter(ctx context.Context) (err error) {
	if r.Reporter == nil {
		_, r.Reporter, err = user_model.GetPossibleUserByID(ctx, r.ReporterID)
	}
	return err
}

func (r *Report) Link() string {
	return fmt.Sprintf("%s/security/reports/%d", r.Repo.Link(), r.Index)
}

func CreateReport(ctx context.Context, report *Report) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		index, err := db.GetNextResourceIndex(ctx, resourceIndexTable, report.RepoID)
		if err != nil {
			return err
		}
		report.Index, report.UUID, report.State = index, uuid.New().String(), StateNew
		return db.Insert(ctx, report)
	})
}

func GetReportByIndex(ctx context.Context, repoID, index int64) (*Report, error) {
	report, has, err := db.Get[Report](ctx, builder.Eq{"repo_id": repoID, "`index`": index})
	if err != nil {
		return nil, err
	} else if !has {
		return nil, ErrReportNotExist{RepoID: repoID, Index: index}
	}
	return report, nil
}

func GetReportByID(ctx context.Context, id int64) (*Report, error) {
	report, has, err := db.GetByID[Report](ctx, id)
	if err != nil {
		return nil, err
	} else if !has {
		return nil, util.NewNotExistErrorf("security report %d does not exist", id)
	}
	return report, nil
}

// GetReportIndexes maps report IDs to their per-repository index
func GetReportIndexes(ctx context.Context, ids []int64) (map[int64]int64, error) {
	if len(ids) == 0 {
		return map[int64]int64{}, nil
	}
	reports := make(map[int64]*Report, len(ids))
	if err := db.GetEngine(ctx).In("id", ids).Cols("id", "`index`").Find(&reports); err != nil {
		return nil, err
	}
	indexes := make(map[int64]int64, len(reports))
	for id, report := range reports {
		indexes[id] = report.Index
	}
	return indexes, nil
}

// UpdateReportCols fails if another request changed the state since the report was loaded
func UpdateReportCols(ctx context.Context, report *Report, loadedState State, cols ...string) error {
	affected, err := db.GetEngine(ctx).Where(builder.Eq{"id": report.ID, "state": loadedState}).Cols(cols...).Update(report)
	if err != nil {
		return err
	} else if affected == 0 {
		return util.NewInvalidArgumentErrorf("the report was changed by someone else")
	}
	return nil
}

func CountOpenReportsByReporter(ctx context.Context, repoID, reporterID int64) (int64, error) {
	return db.GetEngine(ctx).Where(builder.Eq{"repo_id": repoID, "reporter_id": reporterID}.And(builder.In("state", openStates))).Count(new(Report))
}

func HasDuplicates(ctx context.Context, reportID int64) (bool, error) {
	return db.GetEngine(ctx).Where(builder.Eq{"duplicate_of_id": reportID}).Exist(new(Report))
}

type FindReportsOptions struct {
	db.ListOptions
	RepoID    int64
	Viewer    Viewer
	State     State
	IsClosed  optional.Option[bool]
	Disclosed optional.Option[bool]
	Keyword   string
	LabelIDs  []int64
}

func (opts FindReportsOptions) ToConds() builder.Cond {
	cond := opts.Viewer.VisibleCond(opts.RepoID)
	if opts.State != 0 {
		cond = cond.And(builder.Eq{"state": opts.State})
	} else if opts.IsClosed.Has() {
		cond = cond.And(builder.In("state", util.Iif(opts.IsClosed.Value(), closedStates, openStates)))
	}
	if opts.Disclosed.Has() {
		cond = cond.And(util.Iif[builder.Cond](opts.Disclosed.Value(), builder.Gt{"disclosed_unix": 0}, builder.Eq{"disclosed_unix": 0}))
	}
	if opts.Keyword != "" {
		keyword := builder.Like{"title", opts.Keyword}
		if opts.Viewer.IsTriager {
			cond = cond.And(builder.Or(keyword, builder.Like{"content", opts.Keyword}))
		} else {
			cond = cond.And(keyword)
		}
	}
	if opts.Viewer.IsTriager {
		// same semantics as the issue label filter: a negative ID excludes the label, 0 selects reports without labels
		for _, labelID := range opts.LabelIDs {
			switch {
			case labelID > 0:
				cond = cond.And(builder.In("id", builder.Select("report_id").From("security_report_label").Where(builder.Eq{"label_id": labelID})))
			case labelID < 0:
				cond = cond.And(builder.NotIn("id", builder.Select("report_id").From("security_report_label").Where(builder.Eq{"label_id": -labelID})))
			default:
				cond = cond.And(builder.NotIn("id", builder.Select("report_id").From("security_report_label")))
			}
		}
	}
	return cond
}

// FindDuplicateCandidates returns the reports that can be the original of the report, which the service validates again
func FindDuplicateCandidates(ctx context.Context, report *Report) ([]*Report, error) {
	var reports []*Report
	err := db.GetEngine(ctx).Where(builder.Eq{"repo_id": report.RepoID}.
		And(builder.Lt{"`index`": report.Index}).
		And(builder.Neq{"state": StateDuplicate}).
		And(builder.Not{builder.In("state", closedStates).And(builder.Expr("closer_id = reporter_id"))})).
		OrderBy("`index` DESC").Find(&reports)
	return reports, err
}

func GetReportsByIDs(ctx context.Context, ids []int64) (map[int64]*Report, error) {
	reports := make(map[int64]*Report, len(ids))
	return reports, db.GetEngine(ctx).In("id", ids).Find(&reports)
}

func (opts FindReportsOptions) ToOrders() string {
	return "`index` DESC"
}

// DeleteReportsByRepoID only runs when the repository is deleted, reports are never deleted otherwise
func DeleteReportsByRepoID(ctx context.Context, repoID int64) error {
	reportIDs := builder.Select("id").From("security_report").Where(builder.Eq{"repo_id": repoID})
	for _, bean := range []any{new(Activity), new(Guest), new(LabelLink)} {
		if _, err := db.GetEngine(ctx).Where(builder.In("report_id", reportIDs)).Delete(bean); err != nil {
			return err
		}
	}
	if _, err := db.GetEngine(ctx).Where(builder.Eq{"repo_id": repoID}).Delete(new(Report)); err != nil {
		return err
	}
	return db.DeleteResourceIndex(ctx, resourceIndexTable, repoID)
}
