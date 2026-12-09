// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"time"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/json"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	webhook_module "gitea.dev/modules/webhook"

	"xorm.io/builder"
)

// ActionRun represents a run of a workflow file
type ActionRun struct {
	ID                int64
	Title             string
	RepoID            int64                  `xorm:"unique(repo_index) index(repo_status)"`
	Repo              *repo_model.Repository `xorm:"-"`
	OwnerID           int64                  `xorm:"index"`
	WorkflowID        string                 `xorm:"index"`              // the name of workflow file
	Index             int64                  `xorm:"unique(repo_index)"` // a unique number for each run of a repository
	TriggerUserID     int64                  `xorm:"index"`
	TriggerUser       *user_model.User       `xorm:"-"`
	ScheduleID        int64
	Ref               string                       `xorm:"index"` // the commit/tag/… that caused the run
	IsRefDeleted      bool                         `xorm:"-"`
	CommitSHA         string                       `xorm:"index"`
	IsForkPullRequest bool                         // If this is triggered by a PR from a forked repository or an untrusted user, we need to check if it is approved and limit permissions when running the workflow.
	NeedApproval      bool                         // may need approval if it's a fork pull request
	ApprovedBy        int64                        `xorm:"index"` // who approved
	Event             webhook_module.HookEventType // the webhook event that causes the workflow to run
	EventPayload      string                       `xorm:"LONGTEXT"`
	TriggerEvent      string                       // the trigger event defined in the `on` configuration of the triggered workflow
	Status            Status                       `xorm:"index index(repo_status)"`
	Version           int                          `xorm:"version default 0"` // Status could be updated concomitantly, so an optimistic lock is needed
	RawConcurrency    string                       `xorm:"TEXT"`              // raw concurrency

	// WorkflowRepoID/WorkflowCommitSHA record the (repo, commit) the run's workflow file content came from.
	// Always filled (repo-level run = the repo itself; scoped run = the source repo).
	WorkflowRepoID    int64  `xorm:"NOT NULL DEFAULT 0"`
	WorkflowCommitSHA string `xorm:"VARCHAR(64) NOT NULL DEFAULT ''"`
	WorkflowRef       string `xorm:"VARCHAR(255) NOT NULL DEFAULT ''"` // the default branch ref a pull_request_target run read its workflow from, empty for scoped and older runs

	IsScopedRun bool `xorm:"NOT NULL DEFAULT false"` // IsScopedRun explicitly classifies scoped runs.

	// Started and Stopped are identical to the latest attempt after ActionRunAttempt was introduced.
	// When a rerun creates a new latest attempt, they are reset until the new attempt starts and stops.
	Started timeutil.TimeStamp
	Stopped timeutil.TimeStamp

	// PreviousDuration is kept only for legacy runs created before ActionRunAttempt existed.
	// New runs and reruns no longer update this field and use attempt-scoped durations instead.
	PreviousDuration time.Duration

	LatestAttemptID int64 `xorm:"index NOT NULL DEFAULT 0"`
	IsFinalized     bool  `xorm:"NOT NULL DEFAULT false"`

	Created timeutil.TimeStamp `xorm:"created"`
	Updated timeutil.TimeStamp `xorm:"updated"`
}

// ClaimCompletedRun serializes a transition against rerun admission and finalization.
// The caller must hold a transaction until its transition is committed.
func ClaimCompletedRun(ctx context.Context, run *ActionRun) error {
	if !run.Status.IsDone() || run.IsFinalized {
		return util.NewInvalidArgumentErrorf("workflow run is active or finalized and cannot be rerun or finalized")
	}
	res, err := db.GetEngine(ctx).Exec("UPDATE `action_run` SET `version` = `version` + 1 WHERE `id` = ? AND `repo_id` = ? AND `version` = ? AND `latest_attempt_id` = ? AND `is_finalized` = ? AND `status` IN (?, ?, ?, ?)", run.ID, run.RepoID, run.Version, run.LatestAttemptID, false, StatusSuccess, StatusFailure, StatusCancelled, StatusSkipped)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return util.NewAlreadyExistErrorf("workflow run changed or was finalized; reload and try again")
	}
	run.Version++
	if run.LatestAttemptID != 0 {
		attempt, has, err := run.GetLatestAttempt(ctx)
		if err != nil {
			return err
		}
		if !has || !attempt.Status.IsDone() {
			return util.NewInvalidArgumentErrorf("workflow run has an active or missing latest attempt")
		}
	}
	return nil
}

func init() {
	db.RegisterModel(new(ActionRun))
	db.RegisterModel(new(ActionRunIndex))
}

// IsAwaitingApproval reports whether approval can still release the run
func (run *ActionRun) IsAwaitingApproval() bool {
	return run.NeedApproval && !run.Status.IsDone()
}

func (run *ActionRun) HTMLURL(ctxOpt ...context.Context) string {
	if run.Repo == nil {
		return ""
	}
	return fmt.Sprintf("%s/actions/runs/%d", run.Repo.HTMLURL(ctxOpt...), run.ID)
}

func (run *ActionRun) Link() string {
	if run.Repo == nil {
		return ""
	}
	return fmt.Sprintf("%s/actions/runs/%d", run.Repo.Link(), run.ID)
}

func (run *ActionRun) APIURL(ctx context.Context) string {
	if run.Repo == nil {
		return ""
	}
	return fmt.Sprintf("%s/actions/runs/%d", run.Repo.APIURL(ctx), run.ID)
}

func (run *ActionRun) WorkflowLink() string {
	if run.Repo == nil {
		return ""
	}
	// A scoped run's workflow is disambiguated by its source repo, so carry scoped_workflow_source_repo_id back to the run list
	if run.IsScopedRun {
		return fmt.Sprintf("%s/actions/?workflow=%s&scoped_workflow_source_repo_id=%d", run.Repo.Link(), url.QueryEscape(run.WorkflowID), run.WorkflowRepoID)
	}
	return fmt.Sprintf("%s/actions/?workflow=%s", run.Repo.Link(), url.QueryEscape(run.WorkflowID))
}

// RefLink return the url of run's ref
func (run *ActionRun) RefLink() string {
	refName := git.RefName(run.Ref)
	if refName.IsPull() {
		return run.Repo.Link() + "/pulls/" + refName.ShortName()
	}
	return run.Repo.Link() + "/src/" + refName.RefWebLinkPath()
}

// PrettyRef return #id for pull ref or ShortName for others
func (run *ActionRun) PrettyRef() string {
	refName := git.RefName(run.Ref)
	if refName.IsPull() {
		if pullIndex, ok := refName.PullIndex(); ok {
			return "#" + strconv.FormatInt(pullIndex, 10)
		}
	}
	return refName.ShortName()
}

// RefTooltip return a tooltip of run's ref. For pull request, it's the title of the PR, otherwise it's the ShortName.
func (run *ActionRun) RefTooltip() string {
	payload, err := run.GetPullRequestEventPayload()
	if err == nil && payload != nil && payload.PullRequest != nil {
		return payload.PullRequest.Title
	}
	return git.RefName(run.Ref).ShortName()
}

// LoadAttributes load Repo TriggerUser if not loaded
func (run *ActionRun) LoadAttributes(ctx context.Context) error {
	if err := run.LoadRepo(ctx); err != nil {
		return err
	}

	if err := run.Repo.LoadAttributes(ctx); err != nil {
		return err
	}

	return run.LoadTriggerUser(ctx)
}

func (run *ActionRun) LoadTriggerUser(ctx context.Context) (err error) {
	if run.TriggerUser != nil {
		return nil
	}
	run.TriggerUserID, run.TriggerUser, err = user_model.GetPossibleUserByID(ctx, run.TriggerUserID)
	return err
}

func (run *ActionRun) LoadRepo(ctx context.Context) error {
	if run.Repo != nil {
		return nil
	}

	repo, err := repo_model.GetRepositoryByID(ctx, run.RepoID)
	if err != nil {
		return err
	}
	run.Repo = repo
	return nil
}

func (run *ActionRun) Duration() time.Duration {
	d := calculateDuration(run.Started, run.Stopped, run.Status, run.Updated)
	if run.LatestAttemptID == 0 {
		d += run.PreviousDuration
	}
	if d < 0 {
		return 0
	}
	return d
}

// GetLatestAttempt returns
//   - the latest attempt of the run
//   - (nil, false, nil) for legacy runs that have no attempt records
func (run *ActionRun) GetLatestAttempt(ctx context.Context) (*ActionRunAttempt, bool, error) {
	if run.LatestAttemptID == 0 {
		return nil, false, nil
	}
	attempt, err := GetRunAttemptByRepoAndID(ctx, run.RepoID, run.LatestAttemptID)
	if err != nil {
		return nil, false, err
	}
	return attempt, true, nil
}

func (run *ActionRun) GetEffectiveConcurrency(ctx context.Context) (string, bool, error) {
	attempt, has, err := run.GetLatestAttempt(ctx)
	if err != nil {
		return "", false, err
	}
	if has {
		return attempt.ConcurrencyGroup, attempt.ConcurrencyCancel, nil
	}
	return "", false, nil
}

func (run *ActionRun) GetPushEventPayload() (*api.PushPayload, error) {
	if run.Event == webhook_module.HookEventPush {
		var payload api.PushPayload
		if err := json.Unmarshal([]byte(run.EventPayload), &payload); err != nil {
			return nil, err
		}
		return &payload, nil
	}
	return nil, fmt.Errorf("event %s is not a push event", run.Event)
}

func (run *ActionRun) GetPullRequestEventPayload() (*api.PullRequestPayload, error) {
	if run.Event.IsPullRequest() || run.Event.IsPullRequestReview() {
		var payload api.PullRequestPayload
		if err := json.Unmarshal([]byte(run.EventPayload), &payload); err != nil {
			return nil, err
		}
		return &payload, nil
	}
	return nil, fmt.Errorf("event %s is not a pull request event", run.Event)
}

func (run *ActionRun) GetWorkflowRunEventPayload() (*api.WorkflowRunPayload, error) {
	if run.Event == webhook_module.HookEventWorkflowRun {
		var payload api.WorkflowRunPayload
		if err := json.Unmarshal([]byte(run.EventPayload), &payload); err != nil {
			return nil, err
		}
		return &payload, nil
	}
	return nil, fmt.Errorf("event %s is not a workflow run event", run.Event)
}

func (run *ActionRun) IsSchedule() bool {
	return run.ScheduleID > 0
}

// UpdateRepoRunsNumbers updates the number of runs and closed runs of a repository.
// Callers MUST invoke this from outside any transaction that has X-locked action_run rows for the same repo, otherwise, transaction deadlock
func UpdateRepoRunsNumbers(ctx context.Context, repoID int64) {
	if db.InTransaction(ctx) {
		setting.PanicInDevOrTesting("UpdateRepoRunsNumbers must not be called inside a transaction")
	}

	e := db.GetEngine(ctx)

	numActionRuns, err := e.Where("repo_id = ?", repoID).Count(new(ActionRun))
	if err != nil {
		log.Error("UpdateRepoRunsNumbers count num_action_runs for repo %d: %v", repoID, err)
		return
	}

	numClosedActionRuns, err := e.Where("repo_id = ?", repoID).
		In("status", StatusSuccess, StatusFailure, StatusCancelled, StatusSkipped).
		Count(new(ActionRun))
	if err != nil {
		log.Error("UpdateRepoRunsNumbers count num_closed_action_runs for repo %d: %v", repoID, err)
		return
	}

	if _, err := e.ID(repoID).Cols("num_action_runs", "num_closed_action_runs").NoAutoTime().Update(&repo_model.Repository{
		NumActionRuns:       int(numActionRuns),
		NumClosedActionRuns: int(numClosedActionRuns),
	}); err != nil {
		log.Error("UpdateRepoRunsNumbers update repo %d: %v", repoID, err)
	}
}

func GetRunByRepoAndID(ctx context.Context, repoID, runID int64) (*ActionRun, error) {
	var run ActionRun
	has, err := db.GetEngine(ctx).Where("id=? AND repo_id=?", runID, repoID).Get(&run)
	if err != nil {
		return nil, err
	} else if !has {
		return nil, fmt.Errorf("run with id %d: %w", runID, util.ErrNotExist)
	}

	return &run, nil
}

func GetRunsByRepoAndID(ctx context.Context, repoID int64, runIDs []int64) (runs []*ActionRun, err error) {
	if len(runIDs) > 0 {
		err = db.GetEngine(ctx).In("id", runIDs).Where("repo_id=?", repoID).OrderBy("id").Find(&runs)
	}
	return runs, err
}

func GetRunByRepoAndIndex(ctx context.Context, repoID, runIndex int64) (*ActionRun, error) {
	run, has, err := db.Get[ActionRun](ctx, builder.Eq{"repo_id": repoID, "`index`": runIndex})
	if err != nil {
		return nil, err
	} else if !has {
		return nil, fmt.Errorf("run with repo_id %d and index %d: %w", repoID, runIndex, util.ErrNotExist)
	}

	return run, nil
}

func GetLatestRun(ctx context.Context, repoID int64) (*ActionRun, error) {
	run := &ActionRun{}
	has, err := db.GetEngine(ctx).Where("repo_id=?", repoID).Desc("index").Get(run)
	if err != nil {
		return nil, err
	} else if !has {
		return nil, fmt.Errorf("latest run with repo_id %d: %w", repoID, util.ErrNotExist)
	}
	return run, nil
}

func GetWorkflowLatestRun(ctx context.Context, repoID int64, workflowFile, branch, event string) (*ActionRun, error) {
	var run ActionRun
	q := db.GetEngine(ctx).Where("repo_id=?", repoID).
		And("ref = ?", branch).
		And("workflow_id = ?", workflowFile).
		// TODO: the badge only reflects the repo's own (repo-level) runs; a same-named scoped run must not leak in.
		// Support a scoped-workflow badge later by making this source-aware.
		And("is_scoped_run = ?", false)
	if event != "" {
		q.And("event = ?", event)
	}
	has, err := q.Desc("id").Get(&run)
	if err != nil {
		return nil, err
	} else if !has {
		return nil, util.NewNotExistErrorf("run with repo_id %d, ref %s, workflow_id %s", repoID, branch, workflowFile)
	}
	return &run, nil
}

// UpdateRun updates a run.
// It requires the inputted run has Version set.
// It will return error if the version is not matched (it means the run has been changed after loaded).
func UpdateRun(ctx context.Context, run *ActionRun, cols ...string) error {
	sess := db.GetEngine(ctx).ID(run.ID)
	if len(cols) > 0 {
		sess.Cols(cols...)
	}
	run.Title = util.EllipsisDisplayString(run.Title, 255)
	affected, err := sess.Update(run)
	if err != nil {
		return err
	}
	if affected == 0 {
		return errors.New("run has changed")
		// It's impossible that the run is not found, since Gitea never deletes runs.
	}

	return nil
}

type ActionRunIndex db.ResourceIndex

// expandedCallerCond matches a reusable caller that passed its gate, its status aggregated from its children can still be blocked
var expandedCallerCond = builder.Eq{"is_reusable_caller": true, "is_expanded": true}

// GetConcurrencyHolders returns the run attempts and jobs that passed the gate of the concurrency group and are not done yet.
func GetConcurrencyHolders(ctx context.Context, repoID int64, concurrencyGroup string) ([]*ActionRunAttempt, []*ActionRunJob, error) {
	holding := builder.In("status", StatusWaiting, StatusRunning, StatusCancelling)
	return findConcurrencyGroupEntries(ctx, repoID, concurrencyGroup, holding, holding.Or(expandedCallerCond.And(builder.Eq{"status": StatusBlocked})))
}

// GetConcurrencyWaiters returns the run attempts and jobs blocked at the gate of the concurrency group.
func GetConcurrencyWaiters(ctx context.Context, repoID int64, concurrencyGroup string) ([]*ActionRunAttempt, []*ActionRunJob, error) {
	blocked := builder.Eq{"status": StatusBlocked}
	return findConcurrencyGroupEntries(ctx, repoID, concurrencyGroup, blocked, blocked.And(builder.Not{expandedCallerCond}))
}

func findConcurrencyGroupEntries(ctx context.Context, repoID int64, concurrencyGroup string, attemptCond, jobCond builder.Cond) ([]*ActionRunAttempt, []*ActionRunJob, error) {
	groupCond := builder.Eq{"repo_id": repoID, "concurrency_group": concurrencyGroup}
	notAwaitingApproval := func(table string) builder.Cond {
		return builder.NotExists(builder.Select("1").From("action_run").
			Where(builder.Expr("action_run.id = " + table + ".run_id").And(builder.Eq{"action_run.need_approval": true})))
	}
	attempts := make([]*ActionRunAttempt, 0)
	if err := db.GetEngine(ctx).Where(groupCond.And(attemptCond, notAwaitingApproval("action_run_attempt"))).Find(&attempts); err != nil {
		return nil, nil, fmt.Errorf("find run attempts: %w", err)
	}
	jobs := make([]*ActionRunJob, 0)
	if err := db.GetEngine(ctx).Where(groupCond.And(jobCond, notAwaitingApproval("action_run_job"))).Find(&jobs); err != nil {
		return nil, nil, fmt.Errorf("find jobs: %w", err)
	}
	return attempts, jobs, nil
}

func getConcurrencyEntriesToReplace(ctx context.Context, repoID int64, concurrencyGroup string, cancelInProgress bool) ([]*ActionRunAttempt, []*ActionRunJob, error) {
	if !cancelInProgress {
		return GetConcurrencyWaiters(ctx, repoID, concurrencyGroup)
	}
	unfinished := builder.In("status", StatusBlocked, StatusWaiting, StatusRunning, StatusCancelling)
	return findConcurrencyGroupEntries(ctx, repoID, concurrencyGroup, unfinished, unfinished)
}

func CancelPreviousJobsByRunConcurrency(ctx context.Context, attempt *ActionRunAttempt) ([]*ActionRunJob, error) {
	if attempt.ConcurrencyGroup == "" {
		return nil, nil
	}

	attempts, jobs, err := getConcurrencyEntriesToReplace(ctx, attempt.RepoID, attempt.ConcurrencyGroup, attempt.ConcurrencyCancel)
	if err != nil {
		return nil, fmt.Errorf("find concurrent runs and jobs: %w", err)
	}
	jobs = slices.DeleteFunc(jobs, func(job *ActionRunJob) bool { return job.RunID == attempt.RunID })

	// cancel runs in the same concurrency group
	attempts = slices.DeleteFunc(attempts, func(concurrentAttempt *ActionRunAttempt) bool { return concurrentAttempt.RunID == attempt.RunID })
	attemptJobs, err := getRunJobsByAttempts(ctx, attempts)
	if err != nil {
		return nil, fmt.Errorf("find concurrent attempt jobs: %w", err)
	}
	return CancelJobs(ctx, append(jobs, attemptJobs...), false)
}

func getRunJobsByAttempts(ctx context.Context, attempts []*ActionRunAttempt) (jobs []*ActionRunJob, _ error) {
	for chunk := range slices.Chunk(attempts, db.DefaultMaxInSize) {
		attemptIDs := container.FilterSlice(chunk, func(attempt *ActionRunAttempt) (int64, bool) { return attempt.ID, true })
		if err := db.GetEngine(ctx).In("run_attempt_id", attemptIDs).Find(&jobs); err != nil {
			return nil, err
		}
	}
	return jobs, nil
}
