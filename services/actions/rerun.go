// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"fmt"
	"slices"

	"gitea.dev/actionslib/pkg/model"
	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"

	"go.yaml.in/yaml/v4"
)

// GetFailedJobsForRerun returns the failed or cancelled jobs in a run.
func GetFailedJobsForRerun(allJobs []*actions_model.ActionRunJob) []*actions_model.ActionRunJob {
	var jobsToRerun []*actions_model.ActionRunJob

	for _, job := range allJobs {
		if job.Status == actions_model.StatusFailure || job.Status == actions_model.StatusCancelled {
			jobsToRerun = append(jobsToRerun, job)
		}
	}

	return jobsToRerun
}

// RerunWorkflowRunJobs reruns the given jobs of a workflow run.
// An empty jobsToRerun means rerunning the whole run. Otherwise jobsToRerun contains only the user-requested target jobs;
// downstream dependent jobs are expanded internally while building the rerun plan.
//
// The three stages below (legacy backfill, plan build, plan exec) deliberately run in separate DB transactions
// rather than one big outer transaction:
//   - execRerunPlan performs slow work (loading variables, YAML unmarshal, concurrency expression evaluation)
//     before opening its own transaction, so the tx stays focused on inserts/updates.
//     (Exception: reusable workflow caller expansion runs inside the tx, see expandReusableWorkflowCaller's doc.)
//   - The legacy backfill is idempotent-friendly: if it succeeds but a later stage fails, a subsequent rerun
//     will observe run.LatestAttemptID != 0 and skip the backfill, continuing naturally. No data corruption
//     or stuck state results from partial progress.
//
// Fast validations that can catch failures early (workflow disabled, run not done, etc.) are therefore
// pushed into ValidateRerun so we rarely enter createOriginalAttemptForLegacyRun only to fail afterwards.
func RerunWorkflowRunJobs(ctx context.Context, repo *repo_model.Repository, run *actions_model.ActionRun, triggerUser *user_model.User, jobsToRerun []*actions_model.ActionRunJob) (*actions_model.ActionRunAttempt, error) {
	if err := ValidateRerun(ctx, run, repo, triggerUser, jobsToRerun); err != nil {
		return nil, err
	}

	if run.LatestAttemptID == 0 {
		if err := createOriginalAttemptForLegacyRun(ctx, run); err != nil {
			return nil, fmt.Errorf("create attempt for legacy run: %w", err)
		}
	}

	plan, err := buildRerunPlan(ctx, run, triggerUser, jobsToRerun)
	if err != nil {
		return nil, err
	}
	return execRerunPlan(ctx, plan)
}

// ValidateRerun reports, as an invalid argument, why the jobs of the run can't be rerun.
func ValidateRerun(ctx context.Context, run *actions_model.ActionRun, repo *repo_model.Repository, triggerUser *user_model.User, jobsToRerun []*actions_model.ActionRunJob) error {
	if !run.Status.IsDone() {
		return util.NewInvalidArgumentErrorf("this workflow run is not done")
	}
	if repo == nil {
		return util.NewInvalidArgumentErrorf("repo is required")
	}
	if run.RepoID != repo.ID {
		return util.NewInvalidArgumentErrorf("run %d does not belong to repo %d", run.ID, repo.ID)
	}
	for _, job := range jobsToRerun {
		if job.RunID != run.ID {
			return util.NewInvalidArgumentErrorf("job %d does not belong to workflow run %d", job.ID, run.ID)
		}
	}
	if triggerUser == nil {
		return util.NewInvalidArgumentErrorf("trigger user is required")
	}
	cfgUnit := repo.MustGetUnit(ctx, unit.TypeActions)
	cfg := cfgUnit.ActionsConfig()
	if run.IsScopedRun {
		// a required scoped workflow can never be opted out, so a stale disabled flag must not block rerun
		optedOut, err := actions_model.IsScopedWorkflowOptedOut(ctx, cfg, repo.OwnerID, run.WorkflowRepoID, run.WorkflowID)
		if err != nil {
			return err
		}
		if optedOut {
			return util.NewInvalidArgumentErrorf("scoped workflow %s is disabled", run.WorkflowID)
		}
	} else if cfg.IsWorkflowDisabled(run.WorkflowID) {
		return util.NewInvalidArgumentErrorf("workflow %s is disabled", run.WorkflowID)
	}

	// Legacy runs (LatestAttemptID == 0) conceptually have only attempt 1, so they can never be at the cap.
	// For non-legacy runs, look up the latest attempt and reject when its number is already at the configured cap.
	if run.LatestAttemptID > 0 {
		latestAttempt, has, err := run.GetLatestAttempt(ctx)
		if err != nil {
			return fmt.Errorf("GetLatestAttempt: %w", err)
		}
		if has && latestAttempt.Attempt >= setting.Actions.MaxRerunAttempts {
			return util.NewInvalidArgumentErrorf("workflow run has reached the maximum of %d attempts", setting.Actions.MaxRerunAttempts)
		}
	}

	return nil
}

// rerunPlan is a read-only snapshot of the inputs needed to execute a rerun.
// It holds no to-be-persisted entities and no intermediate evaluation results;
// execRerunPlan constructs and evaluates the new ActionRunAttempt itself.
type rerunPlan struct {
	run             *actions_model.ActionRun
	templateAttempt *actions_model.ActionRunAttempt
	templateJobs    actions_model.ActionJobList
	triggerUser     *user_model.User
	rerunAll        bool

	// rerunAttemptJobIDs holds the AttemptJobIDs of jobs that will actually be re-run in the new attempt.
	// If a job here is a reusable caller, the whole subtree under it will be re-run.
	rerunAttemptJobIDs container.Set[int64]

	// ancestorAttemptJobIDs holds the AttemptJobIDs of reusable caller jobs that have only some of their descendants being re-run:
	// the caller itself is NOT re-run as a whole, it stays pass-through and its non-rerun children stay pass-through too.
	ancestorAttemptJobIDs container.Set[int64]

	// skipCloneTemplateJobIDs holds the template-attempt DB row IDs of descendants of any reusable caller in rerunAttemptJobIDs.
	// These jobs should not be cloned, since the caller's lazy expansion will re-insert them fresh.
	skipCloneTemplateJobIDs container.Set[int64]

	// matrixPlaceholderTemplateIDs holds, per dynamic-matrix job whose matrix must be re-derived in the new attempt,
	// the template DB row ID to clone as a restored unexpanded placeholder.
	// The group's remaining combination rows are in matrixSiblingSkipTemplateIDs and are not cloned: they'll be re-expanded.
	matrixPlaceholderTemplateIDs container.Set[int64]
	matrixSiblingSkipTemplateIDs container.Set[int64]
}

// buildRerunPlan constructs a rerunPlan for the given workflow run without writing to the database.
// jobsToRerun contains only the user-requested target jobs. An empty jobsToRerun means the entire run should be rerun.
// It loads the latest attempt as a template and expands jobsToRerun to include all transitive downstream dependents.
// The construction of new-attempt and concurrency evaluation are deferred to execRerunPlan so that the plan remains a pure input snapshot.
func buildRerunPlan(ctx context.Context, run *actions_model.ActionRun, triggerUser *user_model.User, jobsToRerun []*actions_model.ActionRunJob) (*rerunPlan, error) {
	if err := run.LoadAttributes(ctx); err != nil {
		return nil, err
	}

	templateAttempt, hasTemplateAttempt, err := run.GetLatestAttempt(ctx)
	if err != nil {
		return nil, err
	}
	if !hasTemplateAttempt {
		return nil, util.NewNotExistErrorf("latest attempt not found")
	}

	templateJobs, err := actions_model.GetRunJobsByRunAndAttemptID(ctx, run.ID, templateAttempt.ID)
	if err != nil {
		return nil, fmt.Errorf("load template jobs: %w", err)
	}
	if len(templateJobs) == 0 {
		return nil, util.NewNotExistErrorf("no template jobs")
	}

	plan := &rerunPlan{
		run:             run,
		templateAttempt: templateAttempt,
		templateJobs:    templateJobs,
		triggerUser:     triggerUser,
		rerunAll:        len(jobsToRerun) == 0,
	}

	if err := plan.expandRerunJobIDs(jobsToRerun); err != nil {
		return nil, err
	}
	plan.skipCloneTemplateJobIDs = plan.collectResetCallerDescendants()
	plan.collectMatrixCollapse()

	return plan, nil
}

// The emitter decides `if:` once all needs have results, and is the only place expanding a deferred matrix.
func resetJobForRerun(job *actions_model.ActionRunJob, shouldBlock bool) {
	job.Status = util.Iif(shouldBlock, actions_model.StatusBlocked, actions_model.StatusWaiting)
	if job.Status.IsWaiting() && len(job.Needs) > 0 {
		job.Status = actions_model.StatusPending
	}
	job.TaskID = 0
	job.SourceTaskID = 0
	job.Started = 0
	job.Stopped = 0
	job.ConcurrencyGroup = ""
	job.ConcurrencyCancel = false
	job.IsConcurrencyEvaluated = false

	if job.IsReusableCaller {
		job.IsExpanded = false
		job.CallPayload = ""
	}
}

// An ancestor caller of a rerun job runs again through its children, so its timing is cleared.
func markJobPassThrough(job, templateJob *actions_model.ActionRunJob, isAncestor bool) {
	job.TaskID = 0
	job.SourceTaskID = templateJob.EffectiveTaskID()
	job.Started = util.Iif(isAncestor, 0, templateJob.Started)
	job.Stopped = util.Iif(isAncestor, 0, templateJob.Stopped)
}

// execRerunPlan executes the rerun plan built by buildRerunPlan.
// It loads run variables, constructs the new ActionRunAttempt and evaluates run-level concurrency (all outside the transaction to keep the tx short).
// Inside a single database transaction it then inserts the new attempt, clones all template jobs, evaluates job-level concurrency for rerun jobs,
// and updates the run's latest_attempt_id.
// Jobs not in the rerun set are cloned as pass-through: their status is preserved and SourceTaskID points to the original task so the UI can still display their results.
// The attempt's status aggregates all its jobs, pass-through ones included, as rerun jobs skipped by `if:` get no later update.
// Notifications and commit statuses are sent after the transaction commits.
func execRerunPlan(ctx context.Context, plan *rerunPlan) (*actions_model.ActionRunAttempt, error) {
	vars, err := actions_model.GetVariablesOfRun(ctx, plan.run)
	if err != nil {
		return nil, fmt.Errorf("get run %d variables: %w", plan.run.ID, err)
	}

	newAttempt := &actions_model.ActionRunAttempt{
		RepoID:        plan.run.RepoID,
		RunID:         plan.run.ID,
		Attempt:       plan.templateAttempt.Attempt + 1,
		TriggerUserID: plan.triggerUser.ID,
		Status:        actions_model.StatusWaiting,
	}

	if plan.run.RawConcurrency != "" {
		var rawConcurrency model.RawConcurrency
		if err := yaml.Unmarshal([]byte(plan.run.RawConcurrency), &rawConcurrency); err != nil {
			return nil, fmt.Errorf("unmarshal raw concurrency: %w", err)
		}
		inputs, err := dispatchInputsForRunJobs(plan.run, plan.templateJobs)
		if err != nil {
			return nil, err
		}
		if err := EvaluateRunConcurrencyFillModel(ctx, plan.run, newAttempt, &rawConcurrency, vars, inputs); err != nil {
			return nil, err
		}
	}

	var newJobs, newJobsToRerun actions_model.ActionJobList
	var cancelledConcurrencyJobs []*actions_model.ActionRunJob

	latestAttemptID, needApproval, approvedBy := plan.run.LatestAttemptID, plan.run.NeedApproval, plan.run.ApprovedBy
	err = db.WithTx(ctx, func(ctx context.Context) error {
		newAttemptStatus, jobsToCancel, err := PrepareToStartRunWithConcurrency(ctx, newAttempt)
		if err != nil {
			return err
		}
		cancelledConcurrencyJobs = append(cancelledConcurrencyJobs, jobsToCancel...)
		newAttempt.Status = newAttemptStatus
		shouldBlock := newAttemptStatus == actions_model.StatusBlocked

		if err := db.Insert(ctx, newAttempt); err != nil {
			if _, getErr := actions_model.GetRunAttemptByRunIDAndAttemptNum(ctx, plan.run.ID, newAttempt.Attempt); getErr == nil {
				return util.NewAlreadyExistErrorf("workflow run attempt %d for run %d already exists", newAttempt.Attempt, plan.run.ID)
			}
			return err
		}

		plan.run.LatestAttemptID = newAttempt.ID
		if plan.run.NeedApproval { // rerunning is an explicit approval
			plan.run.NeedApproval, plan.run.ApprovedBy = false, plan.triggerUser.ID
		}
		if err := actions_model.UpdateRun(ctx, plan.run, "latest_attempt_id", "need_approval", "approved_by"); err != nil {
			return err
		}

		hasWaitingJobs := false
		newJobs = make(actions_model.ActionJobList, 0, len(plan.templateJobs))
		newJobsToRerun = make(actions_model.ActionJobList, 0, len(plan.rerunAttemptJobIDs))

		// templateIDToNewID maps each template-attempt job's DB ID to its newly-inserted clone's DB ID
		templateIDToNewID := make(map[int64]int64, len(plan.templateJobs))
		slots := maxParallelSlots{}

		for _, templateJob := range plan.templateJobs {
			// descendants of a reset reusable caller are not cloned at all, the caller will re-insert them
			if plan.skipCloneTemplateJobIDs.Contains(templateJob.ID) {
				continue
			}
			// siblings of a collapsed dynamic-matrix job are not cloned either: re-expansion re-inserts them
			if plan.matrixSiblingSkipTemplateIDs.Contains(templateJob.ID) {
				continue
			}

			newJob := cloneRunJobForAttempt(templateJob, newAttempt)

			if plan.matrixPlaceholderTemplateIDs.Contains(templateJob.ID) {
				if err := restoreDeferredMatrixPlaceholder(newJob); err != nil {
					return fmt.Errorf("restore matrix placeholder from job %d: %w", templateJob.ID, err)
				}
			}

			// Remap ParentJobID from template attempts's DB ID -> new attempt's DB ID.
			if templateJob.ParentJobID != 0 {
				newParentID, ok := templateIDToNewID[templateJob.ParentJobID]
				if !ok {
					return fmt.Errorf("clone order violation: parent job %d not yet cloned for child %d",
						templateJob.ParentJobID, templateJob.ID)
				}
				newJob.ParentJobID = newParentID
			}

			var invalidErr error
			invalidKey := "if"
			if plan.rerunAttemptJobIDs.Contains(templateJob.AttemptJobID) {
				resetJobForRerun(newJob, shouldBlock)
				if plan.rerunAll {
					newJob.ReusableWorkflowRef = ""
				}

				invalidErr, err = decideJobIf(ctx, plan.run, newAttempt, newJob, vars)
				if err != nil {
					return fmt.Errorf("evaluate job if: %w", err)
				}

				if newJob.Status == actions_model.StatusWaiting {
					jobsToCancel, runsOnErr, err := admitJob(ctx, newJob, slots, func() error { return invalidRunsOn(newJob) }, func() error {
						return EvaluateJobConcurrencyFillModel(ctx, plan.run, newAttempt, newJob, vars, nil)
					})
					if err != nil {
						return err
					}
					if runsOnErr != nil {
						invalidKey, invalidErr = "runs-on", runsOnErr
					}
					cancelledConcurrencyJobs = append(cancelledConcurrencyJobs, jobsToCancel...)
				}
				newJobsToRerun = append(newJobsToRerun, newJob)
			} else {
				markJobPassThrough(newJob, templateJob, plan.ancestorAttemptJobIDs.Contains(templateJob.AttemptJobID))
			}

			if err := db.Insert(ctx, newJob); err != nil {
				return err
			}
			templateIDToNewID[templateJob.ID] = newJob.ID
			if invalidErr != nil {
				if err := upsertJobErrorSummary(ctx, newJob, invalidKey, invalidErr); err != nil {
					return err
				}
			}

			// expand reusable caller
			if newJob.IsReusableCaller && newJob.Status == actions_model.StatusWaiting && !newJob.IsExpanded {
				if err := expandInlineReusableCaller(ctx, plan.run, newAttempt, newJob, vars); err != nil {
					return err
				}
			}

			// A reusable caller is never dispatched to a runner, so it must not drive the task-version bump.
			hasWaitingJobs = hasWaitingJobs || (newJob.Status == actions_model.StatusWaiting && !newJob.IsReusableCaller)
			newJobs = append(newJobs, newJob)
		}
		if err := checkRunJobLimit(ctx, plan.run.ID, newAttempt.ID, 0); err != nil { // inline reusable expansions only counted the jobs inserted before them
			return err
		}

		// Refresh each ancestor's status from its now-fresh children.
		// `newJobs` is appended top-down (caller before its children), so we walk it in reverse to refresh the deepest ancestor first.
		for _, ancestor := range slices.Backward(newJobs) {
			if !ancestor.IsReusableCaller || !plan.ancestorAttemptJobIDs.Contains(ancestor.AttemptJobID) {
				continue
			}
			if err := actions_model.RefreshReusableCallerStatus(ctx, ancestor); err != nil {
				return fmt.Errorf("refresh ancestor caller %d status: %w", ancestor.ID, err)
			}
		}

		newAttempt.Status = actions_model.AggregateJobStatus(newJobs)
		if err := actions_model.UpdateRunAttempt(ctx, newAttempt, "status"); err != nil {
			return err
		}

		if hasWaitingJobs {
			if err := actions_model.IncreaseTaskVersion(ctx, plan.run.OwnerID, plan.run.RepoID); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		plan.run.LatestAttemptID, plan.run.NeedApproval, plan.run.ApprovedBy = latestAttemptID, needApproval, approvedBy // the caller's run must match the rolled back row
		return nil, err
	}

	if err := plan.run.LoadAttributes(ctx); err != nil {
		return nil, err
	}

	notifyAndEmitFinishedJobs(ctx, cancelledConcurrencyJobs)

	CreateCommitStatusForRunJobs(ctx, plan.run, newJobs...)
	NotifyWorkflowJobsAndRunsStatusUpdate(ctx, newJobsToRerun)

	// Post-commit kick: resolve rerun jobs with needs, children of expanded callers and dependents of skipped jobs.
	if err := EmitJobsIfReadyByRun(plan.run.ID); err != nil {
		log.Error("emit run %d after rerun: %v", plan.run.ID, err)
	}

	return newAttempt, nil
}

// expandRerunJobIDs computes rerunAttemptJobIDs and ancestorAttemptJobIDs from the user-selected jobsToRerun.
func (p *rerunPlan) expandRerunJobIDs(jobsToRerun []*actions_model.ActionRunJob) error {
	// Empty jobsToRerun: rerun the whole latest attempt
	if len(jobsToRerun) == 0 {
		all := make(container.Set[int64], len(p.templateJobs))
		for _, job := range p.templateJobs {
			all.Add(job.AttemptJobID)
		}
		p.rerunAttemptJobIDs = all
		p.ancestorAttemptJobIDs = make(container.Set[int64])
		return nil
	}

	byID := make(map[int64]*actions_model.ActionRunJob, len(p.templateJobs))
	byAttemptJobID := make(map[int64]*actions_model.ActionRunJob, len(p.templateJobs))
	for _, job := range p.templateJobs {
		byID[job.ID] = job
		byAttemptJobID[job.AttemptJobID] = job
	}

	for _, job := range jobsToRerun {
		if _, ok := byID[job.ID]; !ok {
			return util.NewInvalidArgumentErrorf("job %q does not exist in the latest attempt", job.JobID)
		}
	}

	rerunSet := make(container.Set[int64])
	ancestorSet := make(container.Set[int64])
	queue := make([]*actions_model.ActionRunJob, 0, len(jobsToRerun))

	for _, job := range jobsToRerun {
		j := byID[job.ID]
		rerunSet.Add(j.AttemptJobID)
		queue = append(queue, j)
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		// same-scope downstream: siblings whose Needs reference cur.JobID join the rerun set
		for _, candidate := range p.templateJobs {
			if candidate.ParentJobID != cur.ParentJobID {
				continue
			}
			if rerunSet.Contains(candidate.AttemptJobID) || ancestorSet.Contains(candidate.AttemptJobID) {
				continue
			}
			if !slices.Contains(candidate.Needs, cur.JobID) {
				continue
			}
			rerunSet.Add(candidate.AttemptJobID)
			queue = append(queue, candidate)
		}

		// escalate to parent caller as an ancestor so its own siblings get checked next round
		if cur.ParentJobID == 0 {
			continue
		}
		parent, ok := byID[cur.ParentJobID]
		if !ok {
			continue
		}
		if rerunSet.Contains(parent.AttemptJobID) || ancestorSet.Contains(parent.AttemptJobID) {
			continue
		}
		ancestorSet.Add(parent.AttemptJobID)
		queue = append(queue, parent)
	}

	// remove entries whose parent-caller chain already has a rerunSet member
	for atID := range ancestorSet {
		cur := byAttemptJobID[atID]
		for cur.ParentJobID != 0 {
			parent, ok := byID[cur.ParentJobID]
			if !ok {
				break
			}
			if rerunSet.Contains(parent.AttemptJobID) {
				delete(ancestorSet, atID)
				break
			}
			cur = parent
		}
	}

	p.rerunAttemptJobIDs = rerunSet
	p.ancestorAttemptJobIDs = ancestorSet
	return nil
}

// hasRerunDependency reports whether `job` has a needs-reference that points to a job which is itself being rerun (in rerunAttemptJobIDs)
// or is an ancestor caller whose subtree is being rerun (in ancestorAttemptJobIDs).
// Either case means the needs of `job` may produce different results or outputs in the new attempt.
func (p *rerunPlan) hasRerunDependency(job *actions_model.ActionRunJob) bool {
	if len(job.Needs) == 0 {
		return false
	}
	needSet := container.SetOf(job.Needs...)
	for _, sibling := range p.templateJobs {
		if sibling.ParentJobID != job.ParentJobID {
			continue
		}
		if !needSet.Contains(sibling.JobID) {
			continue
		}
		if p.rerunAttemptJobIDs.Contains(sibling.AttemptJobID) || p.ancestorAttemptJobIDs.Contains(sibling.AttemptJobID) {
			return true
		}
	}
	return false
}

// collectResetCallerDescendants walks p.templateJobs and returns the DB IDs of every transitive descendant of any reusable caller whose AttemptJobID is in p.rerunAttemptJobIDs.
// These descendants must NOT be cloned by execRerunPlan: the reset caller will re-insert them with template-matched AttemptJobIDs.
func (p *rerunPlan) collectResetCallerDescendants() container.Set[int64] {
	out := make(container.Set[int64])
	for _, tj := range p.templateJobs {
		if !tj.IsReusableCaller || !p.rerunAttemptJobIDs.Contains(tj.AttemptJobID) {
			continue
		}
		// If this caller's row ID is already in `out`, it means an outer caller has already covered its whole subtree.
		// Skip the redundant walk.
		if out.Contains(tj.ID) {
			continue
		}
		for _, child := range actions_model.CollectAllDescendantJobs(tj, p.templateJobs) {
			out.Add(child.ID)
		}
	}
	return out
}

func cloneRunJobForAttempt(templateJob *actions_model.ActionRunJob, attempt *actions_model.ActionRunAttempt) *actions_model.ActionRunJob {
	return &actions_model.ActionRunJob{
		RunID:                  templateJob.RunID,
		RunAttemptID:           attempt.ID,
		RepoID:                 templateJob.RepoID,
		OwnerID:                templateJob.OwnerID,
		CommitSHA:              templateJob.CommitSHA,
		IsForkPullRequest:      templateJob.IsForkPullRequest,
		Name:                   templateJob.Name,
		Attempt:                attempt.Attempt,
		WorkflowPayload:        slices.Clone(templateJob.WorkflowPayload),
		JobID:                  templateJob.JobID,
		AttemptJobID:           templateJob.AttemptJobID,
		Needs:                  slices.Clone(templateJob.Needs),
		RunsOn:                 slices.Clone(templateJob.RunsOn),
		RunsOnGroup:            templateJob.RunsOnGroup,
		ContinueOnError:        templateJob.ContinueOnError,
		IsMatrixDeferred:       templateJob.IsMatrixDeferred,
		DeferredMatrixPayload:  slices.Clone(templateJob.DeferredMatrixPayload),
		Status:                 templateJob.Status,
		RawConcurrency:         templateJob.RawConcurrency,
		IsConcurrencyEvaluated: templateJob.IsConcurrencyEvaluated,
		ConcurrencyGroup:       templateJob.ConcurrencyGroup,
		ConcurrencyCancel:      templateJob.ConcurrencyCancel,
		TokenPermissions:       templateJob.TokenPermissions,
		MaxParallel:            templateJob.MaxParallel,

		// reusable workflow fields
		IsReusableCaller:        templateJob.IsReusableCaller,
		CallUses:                templateJob.CallUses,
		ReusableWorkflowContent: slices.Clone(templateJob.ReusableWorkflowContent),
		ReusableWorkflowRef:     templateJob.ReusableWorkflowRef,
		CallSecrets:             templateJob.CallSecrets,
		CallPayload:             templateJob.CallPayload,
		IsExpanded:              templateJob.IsExpanded,
		ParentJobID:             templateJob.ParentJobID, // remapped by execRerunPlan
		WorkflowSourceRepoID:    templateJob.WorkflowSourceRepoID,
		WorkflowSourceCommitSHA: templateJob.WorkflowSourceCommitSHA,
	}
}

// createOriginalAttemptForLegacyRun creates a real attempt=1 for a legacy run and updates the existing legacy jobs and artifacts in place
// so the original execution becomes attempt-aware before the rerun plan is built and all subsequent logic can use real attempts.
// Tasks are not modified: they reference jobs by JobID, so updating jobs implicitly carries the new attempt linkage.
func createOriginalAttemptForLegacyRun(ctx context.Context, run *actions_model.ActionRun) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		jobs, err := actions_model.GetRunJobsByRunAndAttemptID(ctx, run.ID, 0)
		if err != nil {
			return fmt.Errorf("load legacy run jobs: %w", err)
		}
		if len(jobs) == 0 {
			return fmt.Errorf("run %d has no jobs", run.ID)
		}

		originalAttempt := &actions_model.ActionRunAttempt{
			RepoID:        run.RepoID,
			RunID:         run.ID,
			Attempt:       1,
			TriggerUserID: run.TriggerUserID,

			// Legacy concurrency fields on ActionRun are intentionally NOT backfilled onto this original attempt.
			// They only matter while a run is actively being scheduled, and backfilling them for completed legacy runs
			// would add migration/runtime cost without changing any future concurrency behavior.

			Status:  run.Status,
			Created: run.Created,
			Started: run.Started,
			Stopped: run.Stopped,
		}

		// Use NoAutoTime so xorm does not overwrite Created with the current time on insert.
		if _, err := db.GetEngine(ctx).NoAutoTime().Insert(originalAttempt); err != nil {
			if _, getErr := actions_model.GetRunAttemptByRunIDAndAttemptNum(ctx, run.ID, originalAttempt.Attempt); getErr == nil {
				return util.NewAlreadyExistErrorf("workflow run attempt %d for run %d already exists", originalAttempt.Attempt, run.ID)
			}
			return err
		}

		// backfill attempt related fields for jobs
		for i, job := range jobs {
			job.RunAttemptID = originalAttempt.ID
			job.Attempt = originalAttempt.Attempt
			job.AttemptJobID = int64(i + 1)
			if _, err := db.GetEngine(ctx).ID(job.ID).Cols("run_attempt_id", "attempt", "attempt_job_id").Update(job); err != nil {
				return fmt.Errorf("backfill legacy run jobs: %w", err)
			}
		}

		// backfill "run_attempt_id" field for artifacts
		if _, err := db.GetEngine(ctx).
			Where("run_id=? AND run_attempt_id=0", run.ID).
			Cols("run_attempt_id").
			Update(&actions_model.ActionArtifact{RunAttemptID: originalAttempt.ID}); err != nil {
			return fmt.Errorf("backfill legacy artifacts: %w", err)
		}

		// update "latest_attempt_id" for the run
		run.LatestAttemptID = originalAttempt.ID
		return actions_model.UpdateRun(ctx, run, "latest_attempt_id")
	})
}

// collectMatrixCollapse decides, per dynamic-matrix job in the rerun set, whether the new
// attempt must re-derive the matrix instead of reusing the previous attempt's combinations,
// and fills matrixPlaceholderTemplateIDs / matrixSiblingSkipTemplateIDs accordingly.
func (p *rerunPlan) collectMatrixCollapse() {
	p.matrixPlaceholderTemplateIDs = make(container.Set[int64])
	p.matrixSiblingSkipTemplateIDs = make(container.Set[int64])

	// Group every template row by the key the rows of one matrix job share.
	type groupKey struct {
		parentJobID int64
		jobID       string
	}
	groups := make(map[groupKey][]*actions_model.ActionRunJob)
	for _, tj := range p.templateJobs {
		key := groupKey{tj.ParentJobID, tj.JobID}
		groups[key] = append(groups[key], tj)
	}

	for _, rows := range groups {
		anchorIdx := slices.IndexFunc(rows, func(j *actions_model.ActionRunJob) bool {
			return len(j.DeferredMatrixPayload) > 0
		})
		if anchorIdx < 0 {
			continue // not a dynamic-matrix job: a plain job, or a matrix expanded at plan time
		}
		anchor := rows[anchorIdx]
		// Descendants of a reset caller are not cloned at all; the caller's expansion re-inserts the job.
		if p.skipCloneTemplateJobIDs.Contains(anchor.ID) {
			continue
		}
		// Gate on the anchor rather than on any row of the group: execRerunPlan only resets a row whose
		// own AttemptJobID is in the rerun set, so restoring the placeholder onto an anchor it treats
		// as pass-through would clone a row that keeps its old terminal status while carrying the raw,
		// unexpanded payload, and nothing expands a job that is not blocked. An anchor can be left
		// out of the rerun set while a sibling is in it: partially re-running the subtree of a
		// matrix-expanded reusable caller puts that combination in ancestorAttemptJobIDs instead.
		if !p.rerunAttemptJobIDs.Contains(anchor.AttemptJobID) {
			continue // pass-through anchor, the group is cloned as-is
		}
		unexpanded := len(rows) == 1 && anchor.IsMatrixDeferred
		if !unexpanded && !p.hasRerunDependency(anchor) {
			continue // needs keep their outputs, reuse the combinations
		}
		p.matrixPlaceholderTemplateIDs.Add(anchor.ID)
		for _, row := range rows {
			if row.ID != anchor.ID {
				p.matrixSiblingSkipTemplateIDs.Add(row.ID)
			}
		}
	}
}
