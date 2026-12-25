// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sync"
	"time"

	"gitea.dev/actionslib/pkg/model"
	runnerv1 "gitea.dev/actionslib/runner/v1"
	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	secret_model "gitea.dev/models/secret"
	"gitea.dev/modules/actions/jobparser"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"

	"go.yaml.in/yaml/v4"
	"google.golang.org/protobuf/types/known/structpb"
)

var (
	taskPickSem     chan struct{}
	taskPickSemOnce sync.Once
)

func taskPickLimiter() chan struct{} {
	taskPickSemOnce.Do(func() {
		taskPickSem = make(chan struct{}, max(1, setting.Actions.MaxConcurrentTaskPicks))
	})
	return taskPickSem
}

// TryPickTask attempts to assign a task to the runner, bounding the number of
// concurrent assignment transactions to avoid a thundering herd when many
// runners poll at once. When the concurrency limit is reached it returns
// throttled=true without touching the DB, so the caller can let the runner
// retry on its next poll instead of advancing its tasks version.
func TryPickTask(ctx context.Context, runner *actions_model.ActionRunner) (task *runnerv1.Task, ok, throttled bool, err error) {
	sem := taskPickLimiter()
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	default:
		return nil, false, true, nil
	}
	task, ok, err = PickTask(ctx, runner)
	return task, ok, false, err
}

// releaseTaskForRunnerCleanup releases a claimed task using a fresh, bounded context. The request context
// is typically already canceled when we reach the release paths below, and a DB transaction on a canceled
// context fails immediately, which would strand the claimed job in running state.
// If the payload of the job can never be assembled, the job fails, otherwise every poll would claim it again before all later jobs.
func releaseTaskForRunnerCleanup(t *actions_model.ActionTask, cause error) {
	ctx, cancel := context.WithTimeout(graceful.GetManager().ShutdownContext(), 10*time.Second)
	defer cancel()
	unbuildable := errors.Is(cause, util.ErrInvalidArgument)
	job, err := actions_model.ReleaseTaskForRunner(ctx, t, util.Iif(unbuildable, actions_model.StatusFailure, actions_model.StatusWaiting))
	if err != nil {
		log.Error("ReleaseTaskForRunner [task_id: %d]: %v", t.ID, err)
		return
	}
	if unbuildable {
		if err := upsertJobErrorSummary(ctx, job, "job", cause); err != nil {
			log.Error("upsertJobErrorSummary [job_id: %d]: %v", job.ID, err)
		}
		notifyAndEmitFinishedJobs(ctx, []*actions_model.ActionRunJob{job})
	}
}

func PickTask(ctx context.Context, runner *actions_model.ActionRunner) (*runnerv1.Task, bool, error) {
	var (
		task       *runnerv1.Task
		job        *actions_model.ActionRunJob
		actionTask *actions_model.ActionTask
	)

	if runner.IsDisabled {
		return nil, false, nil
	}

	if runner.Ephemeral {
		var task actions_model.ActionTask
		has, err := db.GetEngine(ctx).Where("runner_id = ?", runner.ID).Get(&task)
		// Let the runner retry the request, do not allow to proceed
		if err != nil {
			return nil, false, err
		}
		if has {
			if task.Status.In(actions_model.StatusWaiting, actions_model.StatusRunning, actions_model.StatusBlocked, actions_model.StatusCancelling) {
				return nil, false, nil
			}
			// task has been finished, remove it
			_, err = db.DeleteByID[actions_model.ActionRunner](ctx, runner.ID)
			if err != nil {
				return nil, false, err
			}
			return nil, false, errors.New("runner has been removed")
		}
	}

	t, cancelledJobs, err := actions_model.CreateTaskForRunner(ctx, runner)
	notifyAndEmitFinishedJobs(context.WithoutCancel(ctx), cancelledJobs) // the cancellations are committed even if the runner went away
	if err != nil {
		return nil, false, fmt.Errorf("CreateTaskForRunner: %w", err)
	}
	if t == nil {
		return nil, false, nil
	}

	task, job, err = buildRunnerTask(ctx, t)
	if err != nil {
		// The job was already claimed but assembling its payload failed; release the
		// claim so the job returns to the waiting queue or fails instead of being stranded in
		// running state with no runner ever executing it.
		releaseTaskForRunnerCleanup(t, err)
		return nil, false, err
	}
	actionTask = t

	CreateCommitStatusForRunJobs(ctx, job.Run, job)
	NotifyWorkflowJobStatusUpdateWithTask(ctx, job, actionTask)
	// job.Run is loaded inside the transaction before UpdateRunJob sets run.Started,
	// so Started is zero only on the very first pick-up of that run.
	if job.Run.Started.IsZero() {
		NotifyWorkflowRunStatusUpdateWithReload(ctx, job.RepoID, job.RunID)
	}

	// The job is claimed and its payload assembled, but if the request context was cancelled meanwhile, response can no longer reach the runner.
	// Release the claim so another runner can pick the job up.
	if err := ctx.Err(); err != nil {
		releaseTaskForRunnerCleanup(t, err)
		return nil, false, err
	}

	return task, true, nil
}

// buildRunnerTask assembles the runner-facing task payload for an already-claimed
// task. All operations are read-only; on error the caller releases the claim.
func buildRunnerTask(ctx context.Context, t *actions_model.ActionTask) (*runnerv1.Task, *actions_model.ActionRunJob, error) {
	if err := t.LoadAttributes(ctx); err != nil {
		return nil, nil, fmt.Errorf("task LoadAttributes: %w", err)
	}
	job := t.Job

	secrets, err := secret_model.GetSecretsOfTask(ctx, t)
	if err != nil {
		return nil, nil, fmt.Errorf("GetSecretsOfTask: %w", err)
	}

	vars, err := actions_model.GetVariablesOfRun(ctx, t.Job.Run)
	if err != nil {
		return nil, nil, fmt.Errorf("GetVariablesOfRun: %w", err)
	}

	needs, err := findTaskNeeds(ctx, job)
	if err != nil {
		return nil, nil, fmt.Errorf("findTaskNeeds: %w", err)
	}

	taskContext, err := generateTaskContext(ctx, t)
	if err != nil {
		return nil, nil, fmt.Errorf("generateTaskContext: %w", err)
	}

	payload, err := runnerWorkflowPayload(ctx, job)
	if err != nil {
		return nil, nil, fmt.Errorf("runnerWorkflowPayload: %w", err)
	}

	return &runnerv1.Task{
		Id:              t.ID,
		WorkflowPayload: payload,
		Context:         taskContext,
		Secrets:         secrets,
		Vars:            vars,
		Needs:           needs,
	}, job, nil
}

// runnerWorkflowPayload sets the job `if:` to `always()` as Gitea has decided it, and pins `$/` steps to the job's workflow source, which a runner doesn't know.
func runnerWorkflowPayload(ctx context.Context, job *actions_model.ActionRunJob) ([]byte, error) {
	swf, parsedJob, err := jobparser.ParseRawSingleWorkflow(job.WorkflowPayload)
	if err != nil {
		return nil, err
	}
	parsedJob.If = yaml.Node{Kind: yaml.ScalarNode, Value: "always()"}
	var source *repo_model.Repository
	var sourceSHA string
	for _, step := range parsedJob.Steps {
		uses, err := model.ParseActionUses(step.Uses)
		if err != nil || uses.Kind != model.ActionUsesSelfRepo {
			continue
		}
		if source == nil {
			var runnerResolves bool
			if sourceSHA, runnerResolves = selfRepoSourceCommit(job.Run, job); runnerResolves {
				break
			}
			source, err = repo_model.GetRepositoryByID(ctx, job.WorkflowSourceRepoID)
			if repo_model.IsErrRepoNotExist(err) {
				break
			}
			if err != nil {
				return nil, err
			}
		}
		step.Uses = "self:" + path.Join(source.FullName(), uses.Path) + "@" + sourceSHA
	}
	if err := swf.SetJob(job.JobID, parsedJob); err != nil {
		return nil, err
	}
	return swf.Marshal()
}

// selfRepoSourceCommit returns the commit `$/` steps of a workflow from source must resolve at,
// and whether a runner resolves them there by itself, as it uses `github.repository` at `github.sha`.
func selfRepoSourceCommit(run *actions_model.ActionRun, source *actions_model.ActionRunJob) (sha string, runnerResolves bool) {
	sha = resolveSameRepoWorkflowSourceCommit(run, source)
	_, _, _, runSHA := runRefs(run)
	return sha, source.WorkflowSourceRepoID == run.RepoID && sha == runSHA
}

func generateTaskContext(ctx context.Context, t *actions_model.ActionTask) (*structpb.Struct, error) {
	giteaRuntimeToken, err := CreateAuthorizationToken(t.ID, t.Job.RunID, t.JobID)
	if err != nil {
		return nil, err
	}

	gitCtx := GenerateGiteaContext(ctx, t.Job.Run, nil, t.Job)
	if t.Job.ParentJobID > 0 {
		if err := setCalledWorkflowContext(ctx, t.Job, gitCtx); err != nil {
			return nil, err
		}
	}
	gitCtx["token"] = t.Token
	gitCtx["gitea_runtime_token"] = giteaRuntimeToken
	if allowed, err := taskAllowsOIDCToken(ctx, t); err != nil {
		return nil, err
	} else if allowed {
		requestToken, err := signActionsClaims(actionsClaims{Scp: idTokenRequestScope, TaskID: t.ID})
		if err != nil {
			return nil, err
		}
		gitCtx["actions_id_token_request_url"] = OIDCIssuer() + "/token?" // actions/core appends "&audience=..."
		gitCtx["actions_id_token_request_token"] = requestToken
	}

	return structpb.NewStruct(gitCtx)
}

func findTaskNeeds(ctx context.Context, taskJob *actions_model.ActionRunJob) (map[string]*runnerv1.TaskNeed, error) {
	taskNeeds, _, err := FindTaskNeeds(ctx, taskJob)
	if err != nil {
		return nil, err
	}
	ret := make(map[string]*runnerv1.TaskNeed, len(taskNeeds))
	for jobID, taskNeed := range taskNeeds {
		ret[jobID] = &runnerv1.TaskNeed{
			Outputs: taskNeed.Outputs,
			Result:  runnerv1.Result(taskNeed.Result),
		}
	}
	return ret, nil
}

// setCalledWorkflowContext rewrites the context for older runners, newer runners undo it via `gitea_workflow_call`.
func setCalledWorkflowContext(ctx context.Context, job *actions_model.ActionRunJob, gitCtx GiteaContext) error {
	inputs, err := getInputsForJob(ctx, job.Run, job)
	if err != nil {
		return err
	}
	event, _ := gitCtx["event"].(map[string]any)
	workflowCall := map[string]any{"original_event_name": gitCtx["event_name"], "inputs": inputs}
	if eventInputs, ok := event["inputs"]; ok {
		workflowCall["original_event_inputs"] = eventInputs
	}
	gitCtx["gitea_workflow_call"] = workflowCall
	gitCtx["event_name"] = "workflow_call"
	if event != nil {
		event["inputs"] = inputs
	}
	return nil
}
