// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"fmt"
	"slices"
	"time"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	unit_model "gitea.dev/models/unit"
	"gitea.dev/modules/actions"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	webhook_module "gitea.dev/modules/webhook"
)

// StopZombieTasks stops tasks in running/cancelling status that haven't been updated for a long time
func StopZombieTasks(ctx context.Context) error {
	return stopTasksByStatuses(ctx, actions_model.FindTaskOptions{
		UpdatedBefore: timeutil.TimeStamp(time.Now().Add(-setting.Actions.ZombieTaskTimeout).Unix()),
	}, actions_model.StatusRunning, actions_model.StatusCancelling)
}

// StopEndlessTasks stops running tasks with continuous updates that don't end for a long time.
// StatusRunning only: the threshold is the task's *start* time, so including StatusCancelling would kill a
// task mid post-cancel cleanup. StopZombieTasks covers a stalled one, keying off the last update instead.
func StopEndlessTasks(ctx context.Context) error {
	return stopTasksByStatuses(ctx, actions_model.FindTaskOptions{
		StartedBefore: timeutil.TimeStamp(time.Now().Add(-setting.Actions.EndlessTaskTimeout).Unix()),
	}, actions_model.StatusRunning)
}

func stopTasksByStatuses(ctx context.Context, opts actions_model.FindTaskOptions, statuses ...actions_model.Status) error {
	for _, status := range statuses {
		optsByStatus := opts
		optsByStatus.Status = status
		if err := stopTasks(ctx, optsByStatus); err != nil {
			return err
		}
	}

	return nil
}

func CancelPreviousJobs(ctx context.Context, repoID int64, ref, workflowID string, event webhook_module.HookEventType) error {
	jobs, err := actions_model.CancelPreviousJobs(ctx, repoID, ref, workflowID, event)
	notifyAndEmitFinishedJobs(ctx, jobs)
	return err
}

func CleanRepoScheduleTasks(ctx context.Context, repo *repo_model.Repository) error {
	jobs, err := actions_model.CleanRepoScheduleTasks(ctx, repo)
	notifyAndEmitFinishedJobs(ctx, jobs)
	return err
}

// SwitchSchedulesToDefaultBranch cancels the running schedule runs of the old default branch
// and replaces the schedules with the ones on the current default branch
func SwitchSchedulesToDefaultBranch(ctx context.Context, repo *repo_model.Repository, oldDefaultBranch string) {
	if err := actions_model.DeleteScheduleTaskByRepo(ctx, repo.ID); err != nil {
		log.Error("DeleteScheduleTaskByRepo: %v", err)
	}
	if err := CancelPreviousJobs(ctx, repo.ID, git.RefNameFromBranch(oldDefaultBranch).String(), "", webhook_module.HookEventSchedule); err != nil {
		log.Error("CancelPreviousJobs: %v", err)
	}
	if repo.UnitEnabled(ctx, unit_model.TypeActions) {
		if err := DetectAndHandleSchedules(ctx, repo); err != nil {
			log.Error("DetectAndHandleSchedules: %v", err)
		}
	}
}

func shouldBlockByConcurrency(
	ctx context.Context,
	repoID int64,
	group string,
	isOtherAttempt func(*actions_model.ActionRunAttempt) bool,
	isOtherJob func(*actions_model.ActionRunJob) bool,
) (bool, error) {
	if group == "" {
		return false, nil
	}
	attempts, jobs, err := actions_model.GetConcurrencyHolders(ctx, repoID, group)
	if err != nil {
		return false, fmt.Errorf("GetConcurrencyHolders: %w", err)
	}
	return slices.ContainsFunc(attempts, isOtherAttempt) || slices.ContainsFunc(jobs, isOtherJob), nil
}

func shouldBlockJobByConcurrency(ctx context.Context, job *actions_model.ActionRunJob) (bool, error) {
	if job.RawConcurrency != "" && !job.IsConcurrencyEvaluated {
		// when the job depends on other jobs, we cannot evaluate its concurrency, so it should be blocked and will be evaluated again when its dependencies are done
		return true, nil
	}
	if job.ConcurrencyGroup == "" {
		return false, nil
	}
	callerIDs, err := actions_model.GetAncestorCallerIDs(ctx, job)
	if err != nil {
		return false, err
	}
	// the job's own attempt and callers may declare the same group, they must not block their own job
	return shouldBlockByConcurrency(ctx, job.RepoID, job.ConcurrencyGroup,
		func(a *actions_model.ActionRunAttempt) bool { return a.ID != job.RunAttemptID },
		func(j *actions_model.ActionRunJob) bool { return !callerIDs.Contains(j.ID) },
	)
}

func shouldBlockRunByConcurrency(ctx context.Context, attempt *actions_model.ActionRunAttempt) (bool, error) {
	// the run's own attempt and jobs may declare the same group, they must not block their own run
	return shouldBlockByConcurrency(ctx, attempt.RepoID, attempt.ConcurrencyGroup,
		func(a *actions_model.ActionRunAttempt) bool { return a.RunID != attempt.RunID },
		func(j *actions_model.ActionRunJob) bool { return j.RunID != attempt.RunID },
	)
}

func prepareToStartWithConcurrency(
	cancelName string,
	cancelPrev func() ([]*actions_model.ActionRunJob, error),
	checkBlock func() (bool, error),
) (actions_model.Status, []*actions_model.ActionRunJob, error) {
	// cancel before checking, so the jobs this cancellation finishes no longer hold the group
	jobs, err := cancelPrev()
	if err != nil {
		return actions_model.StatusBlocked, nil, fmt.Errorf("%s: %w", cancelName, err)
	}
	shouldBlock, err := checkBlock()
	if err != nil {
		return actions_model.StatusBlocked, nil, err
	}
	return util.Iif(shouldBlock, actions_model.StatusBlocked, actions_model.StatusWaiting), jobs, nil
}

// PrepareToStartJobWithConcurrency prepares a job to start by its evaluated concurrency group and cancelling previous jobs if necessary.
// It returns the new status of the job (either StatusBlocked or StatusWaiting), any cancelled jobs, and any error encountered during the process.
func PrepareToStartJobWithConcurrency(ctx context.Context, job *actions_model.ActionRunJob) (actions_model.Status, []*actions_model.ActionRunJob, error) {
	return prepareToStartWithConcurrency("CancelPreviousJobsByJobConcurrency",
		func() ([]*actions_model.ActionRunJob, error) {
			return actions_model.CancelPreviousJobsByJobConcurrency(ctx, job)
		},
		func() (bool, error) { return shouldBlockJobByConcurrency(ctx, job) },
	)
}

// PrepareToStartRunWithConcurrency prepares a run attempt to start by its evaluated concurrency group and cancelling previous jobs if necessary.
// It returns the new status of the run attempt (either StatusBlocked or StatusWaiting), any cancelled jobs, and any error encountered during the process.
func PrepareToStartRunWithConcurrency(ctx context.Context, attempt *actions_model.ActionRunAttempt) (actions_model.Status, []*actions_model.ActionRunJob, error) {
	return prepareToStartWithConcurrency("CancelPreviousJobsByRunConcurrency",
		func() ([]*actions_model.ActionRunJob, error) {
			return actions_model.CancelPreviousJobsByRunConcurrency(ctx, attempt)
		},
		func() (bool, error) { return shouldBlockRunByConcurrency(ctx, attempt) },
	)
}

func stopTasks(ctx context.Context, opts actions_model.FindTaskOptions) error {
	tasks, err := db.Find[actions_model.ActionTask](ctx, opts)
	if err != nil {
		return fmt.Errorf("find tasks: %w", err)
	}

	jobs := make([]*actions_model.ActionRunJob, 0, len(tasks))
	for _, task := range tasks {
		if err := db.WithTx(ctx, func(ctx context.Context) error {
			stopStatus := actions_model.StatusFailure
			if task.Status == actions_model.StatusCancelling {
				stopStatus = actions_model.StatusCancelled
			}
			if err := actions_model.StopTask(ctx, task.ID, stopStatus); err != nil {
				return err
			}
			if err := task.LoadJob(ctx); err != nil {
				return err
			}
			jobs = append(jobs, task.Job)
			return nil
		}); err != nil {
			log.Warn("Cannot stop task %v: %v", task.ID, err)
			continue
		}

		remove, err := actions.TransferLogs(ctx, task.LogFilename)
		if err != nil {
			log.Warn("Cannot transfer logs of task %v: %v", task.ID, err)
			continue
		}
		task.LogInStorage = true
		if err := actions_model.UpdateTask(ctx, task, "log_in_storage"); err != nil {
			log.Warn("Cannot update task %v: %v", task.ID, err)
			continue
		}
		remove()
	}

	notifyAndEmitFinishedJobs(ctx, jobs)

	return nil
}

// CancelAbandonedJobs cancels jobs that have not been picked by any runner for a long time
func CancelAbandonedJobs(ctx context.Context) error {
	abandonedJobs, err := db.Find[actions_model.ActionRunJob](ctx, actions_model.FindRunJobOptions{
		Statuses:      []actions_model.Status{actions_model.StatusWaiting, actions_model.StatusBlocked, actions_model.StatusPending},
		UpdatedBefore: timeutil.TimeStampNow().AddDuration(-setting.Actions.AbandonedJobTimeout),
	})
	if err != nil {
		log.Warn("find abandoned jobs: %v", err)
		return err
	}

	updatedJobs, err := actions_model.CancelJobs(ctx, abandonedJobs, false)
	if err != nil {
		log.Warn("cancel abandoned jobs: %v", err)
	}

	notifyAndEmitFinishedJobs(ctx, updatedJobs)

	return nil
}
