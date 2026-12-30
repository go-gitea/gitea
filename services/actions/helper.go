// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/modules/actions/jobparser"
	"gitea.dev/modules/container"
	"gitea.dev/modules/json"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	webhook_module "gitea.dev/modules/webhook"
)

// dispatchInputsForJob types a top-level job's `inputs.*` from EventPayload, empty for other events.
func dispatchInputsForJob(run *actions_model.ActionRun, job *actions_model.ActionRunJob) (map[string]any, error) {
	if run.Event != webhook_module.HookEventWorkflowDispatch {
		return map[string]any{}, nil
	}
	var payload api.WorkflowDispatchPayload
	if err := json.Unmarshal([]byte(run.EventPayload), &payload); err != nil {
		return nil, err
	}
	if payload.Inputs == nil {
		payload.Inputs = map[string]any{} // nil reads as "unresolved" in EvaluateRunConcurrencyFillModel
	}
	swf, _, err := jobparser.ParseRawSingleWorkflow(job.WorkflowPayload)
	if err != nil {
		return nil, util.NewInvalidArgumentErrorf("parse job %d workflow payload: %v", job.ID, err)
	}
	dispatch := swf.WorkflowDispatchConfig()
	if dispatch == nil { // without it the values would silently stay untyped
		return nil, util.NewInvalidArgumentErrorf("job %d payload declares no workflow_dispatch", job.ID)
	}
	coerceDispatchInputTypes(dispatch, payload.Inputs)
	return payload.Inputs, nil
}

// dispatchInputsForRunJobs answers for the whole run, off any top-level job's workflow header.
func dispatchInputsForRunJobs(run *actions_model.ActionRun, jobs []*actions_model.ActionRunJob) (map[string]any, error) {
	for _, job := range jobs {
		if job.ParentJobID == 0 {
			return dispatchInputsForJob(run, job)
		}
	}
	return nil, fmt.Errorf("run %d: no top-level job to read the workflow_dispatch declaration from", run.ID)
}

// getInputsForJob returns the `inputs.*` top-level expression context for a job's evaluation.
//   - For top-level jobs, it falls back to the run's dispatch inputs (empty for non-dispatch events)
//   - For reusable workflow children (and nested callers), this is calledWorkflowInputs of the direct parent caller
func getInputsForJob(ctx context.Context, run *actions_model.ActionRun, job *actions_model.ActionRunJob) (map[string]any, error) {
	return getInputsForJobWithAncestors(ctx, run, job, nil)
}

func getInputsForJobWithAncestors(ctx context.Context, run *actions_model.ActionRun, job *actions_model.ActionRunJob, ancestors []*actions_model.ActionRunJob) (map[string]any, error) {
	if job.ParentJobID == 0 {
		return dispatchInputsForJob(run, job)
	}

	var caller *actions_model.ActionRunJob
	if len(ancestors) > 0 {
		caller, ancestors = ancestors[0], ancestors[1:]
	} else {
		var err error
		caller, err = actions_model.GetRunJobByRunAndID(ctx, run.ID, job.ParentJobID)
		if err != nil {
			return nil, fmt.Errorf("getInputsForJobWithAncestors: load caller job %d: %w", job.ParentJobID, err)
		}
	}
	workflowCallInputs, err := decodeWorkflowCallInputs(caller)
	if err != nil {
		return nil, err
	}
	return calledWorkflowInputs(ctx, run, caller, ancestors, workflowCallInputs)
}

func decodeWorkflowCallInputs(caller *actions_model.ActionRunJob) (map[string]any, error) {
	var p api.WorkflowCallPayload
	if caller.CallPayload != "" {
		if err := json.Unmarshal([]byte(caller.CallPayload), &p); err != nil {
			return nil, util.NewInvalidArgumentErrorf("decode caller %d payload: %v", caller.ID, err)
		}
	}
	return p.Inputs, nil
}

// calledWorkflowInputs overlays the run's dispatch inputs with `workflowCallInputs`, as GitHub does.
func calledWorkflowInputs(ctx context.Context, run *actions_model.ActionRun, caller *actions_model.ActionRunJob, ancestors []*actions_model.ActionRunJob, workflowCallInputs map[string]any) (map[string]any, error) {
	if run.Event == webhook_module.HookEventWorkflowDispatch && len(ancestors) == 0 {
		var err error
		ancestors, err = actions_model.GetAncestorCallers(ctx, caller)
		if err != nil {
			return nil, err
		}
	}
	top := caller
	if len(ancestors) > 0 {
		top = ancestors[len(ancestors)-1]
	}
	inputs, err := dispatchInputsForJob(run, top)
	if err != nil {
		return nil, err
	}
	overlaid := make(container.Set[string], len(workflowCallInputs)) // input names are case-insensitive
	for name := range workflowCallInputs {
		overlaid.Add(strings.ToLower(name))
	}
	maps.DeleteFunc(inputs, func(key string, _ any) bool { return overlaid.Contains(strings.ToLower(key)) })
	maps.Copy(inputs, workflowCallInputs)
	return inputs, nil
}

// evaluateJobIf evaluates a job's `if:`. An invalid `if:` skips the job and is reported in its summary.
func evaluateJobIf(ctx context.Context, run *actions_model.ActionRun, attempt *actions_model.ActionRunAttempt, job *actions_model.ActionRunJob, jobResults map[string]*jobparser.JobResult, vars map[string]string, allNeedsSucceed bool) (bool, error) {
	shouldStart, err := resolveJobIf(ctx, run, attempt, job, jobResults, vars, allNeedsSucceed)
	if errors.Is(err, util.ErrInvalidArgument) {
		return false, upsertJobErrorSummary(ctx, job, "if", err)
	}
	return shouldStart, err
}

// decideJobIf skips a waiting job whose `if:` is false before its insertion, an invalid `if:` is returned for the job's summary.
func decideJobIf(ctx context.Context, run *actions_model.ActionRun, attempt *actions_model.ActionRunAttempt, job *actions_model.ActionRunJob, vars map[string]string) (invalidIf, err error) {
	if job.Status != actions_model.StatusWaiting {
		return nil, nil
	}
	shouldStart, err := resolveJobIf(ctx, run, attempt, job, nil, vars, true)
	if errors.Is(err, util.ErrInvalidArgument) {
		invalidIf, err = err, nil
	}
	if !shouldStart {
		job.Status = actions_model.StatusSkipped
	}
	return invalidIf, err
}

// resolveJobIf evaluates a job's `if:` and returns an invalid `if:` as util.ErrInvalidArgument.
func resolveJobIf(ctx context.Context, run *actions_model.ActionRun, attempt *actions_model.ActionRunAttempt, job *actions_model.ActionRunJob, jobResults map[string]*jobparser.JobResult, vars map[string]string, allNeedsSucceed bool) (bool, error) {
	parsedJob, err := job.ParseJob()
	if err != nil {
		return false, util.NewInvalidArgumentErrorf("%v", err)
	}
	// Empty `if:` reduces to implicit `success()` - true iff every need finished as Success.
	if len(parsedJob.If.Value) == 0 {
		return allNeedsSucceed, nil
	}
	inputs, err := getInputsForJob(ctx, run, job)
	if err != nil {
		return false, err
	}
	// GenerateGiteaContext dereferences the run's repo and trigger user, so load them here instead of
	// relying on whatever the caller happened to load before.
	if err := run.LoadRepo(ctx); err != nil {
		return false, err
	}
	if err := run.LoadTriggerUser(ctx); err != nil {
		return false, err
	}
	gitCtx := GenerateGiteaContext(ctx, run, attempt, job)
	gitCtx["job"] = "" // github.com decides a job's `if:` before the job exists
	shouldStart, err := jobparser.EvaluateJobIfExpression(job.JobID, parsedJob, gitCtx, jobResults, vars, inputs)
	if err != nil {
		return false, util.NewInvalidArgumentErrorf("%v", err)
	}
	return shouldStart, nil
}

func upsertJobErrorSummary(ctx context.Context, job *actions_model.ActionRunJob, key string, err error) error {
	content := fmt.Sprintf("Error when evaluating `%s` for job `%s`.\n\n```\n%v\n```\n", key, job.JobID, util.TruncateStringBytes(err.Error(), 64*1024))
	return actions_model.UpsertActionRunJobSummary(ctx, job.RepoID, job.RunID, job.RunAttemptID, job.ID, 0, actions_model.JobSummaryContentTypeMarkdown, []byte(content))
}

// invalidRunsOn returns github.com's error for the job's evaluated runs-on.
func invalidRunsOn(job *actions_model.ActionRunJob) error {
	parsed, err := job.ParseJob()
	if err != nil {
		return err
	}
	if problem := parsed.RunsOnProblem(); problem != "" {
		return errors.New(problem)
	}
	return nil
}

// admitJob gates a job whose `if:` passed, a slot-starved job stays blocked without checking runs-on or cancelling its group peers.
func admitJob(ctx context.Context, job *actions_model.ActionRunJob, slots maxParallelSlots, checkRunsOn, evaluateConcurrency func() error) (cancelled []*actions_model.ActionRunJob, runsOnErr, err error) {
	if !slots.available(job) {
		applyMaxParallel(job, slots)
		return nil, nil, nil
	}
	if checkRunsOn != nil {
		if runsOnErr = checkRunsOn(); runsOnErr != nil {
			job.Status, job.Stopped = actions_model.StatusFailure, timeutil.TimeStampNow()
			return nil, runsOnErr, nil
		}
	}
	if evaluateConcurrency != nil && job.RawConcurrency != "" {
		if err := evaluateConcurrency(); err != nil {
			return nil, nil, fmt.Errorf("evaluate job concurrency: %w", err)
		}
	}
	job.Status, cancelled, err = PrepareToStartJobWithConcurrency(ctx, job)
	if err != nil {
		return nil, nil, fmt.Errorf("prepare to start job with concurrency: %w", err)
	}
	applyMaxParallel(job, slots)
	return cancelled, nil, nil
}

func findJobNeedsAndFillJobResults(ctx context.Context, job *actions_model.ActionRunJob) (map[string]*jobparser.JobResult, error) {
	taskNeeds, jobsByID, err := FindTaskNeeds(ctx, job)
	if err != nil {
		return nil, fmt.Errorf("find task needs: %w", err)
	}
	jobResults := make(map[string]*jobparser.JobResult, len(taskNeeds)+1)
	for jobID, taskNeed := range taskNeeds {
		jobResults[jobID] = &jobparser.JobResult{
			Result:  taskNeed.Result.String(),
			Outputs: taskNeed.Outputs,
		}
	}
	jobResults[job.JobID] = &jobparser.JobResult{
		Needs: job.Needs,
	}
	if len(job.Needs) == 0 {
		return jobResults, nil
	}

	queue := append([]string(nil), job.Needs...)
	for len(queue) > 0 {
		jobID := queue[0]
		queue = queue[1:]
		if len(jobsByID[jobID]) == 0 {
			continue
		}
		if jobResults[jobID] == nil {
			jobResults[jobID] = &jobparser.JobResult{Result: actions_model.AggregateJobStatus(jobsByID[jobID]).String()}
		}
		if jobResults[jobID].Needs != nil {
			continue
		}
		jobResults[jobID].Needs = jobsByID[jobID][0].Needs
		queue = append(queue, jobResults[jobID].Needs...)
	}
	return jobResults, nil
}
