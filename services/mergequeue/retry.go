// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mergequeue

import (
	"context"
	"errors"
	"slices"

	actions_model "gitea.dev/models/actions"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/glob"
	"gitea.dev/modules/log"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	webhook_module "gitea.dev/modules/webhook"
	actions_service "gitea.dev/services/actions"
)

var rerunWorkflowRunJobs = actions_service.RerunWorkflowRunJobs

type checkRetry struct {
	wait   bool                                 // a retry is possible or already running
	reruns []runRerun                           // finished runs to rerun
	reason issues_model.MergeQueueRemovalReason // when not waiting
}

type runRerun struct {
	run  *actions_model.ActionRun
	jobs []*actions_model.ActionRunJob
}

// planCheckRetry traces each failed required status to the merge_group job that posted it. Anything else, such as an
// external status, or a run out of retries, can't be retried.
func (s *queueState) planCheckRetry(ctx context.Context, entry *QueueEntry, statuses []*git_model.CommitStatus, required []string) (checkRetry, error) {
	noRetry := checkRetry{reason: issues_model.MergeQueueRemovedChecksFailed}
	retries := int64(s.rule.MergeQueue.FailedCheckRetries)
	if retries == 0 {
		return noRetry, nil
	}
	if _, err := s.repo.GetUnit(ctx, unit.TypeActions); repo_model.IsErrUnitTypeNotExist(err) {
		return noRetry, nil
	} else if err != nil {
		return noRetry, err
	}
	if blocked, err := entry.IsBlocked(ctx, s.gitRepo, s.rule); err != nil || blocked { // a retry runs as the enqueuer
		return checkRetry{reason: issues_model.MergeQueueRemovedNotMergeable}, err
	}
	requiredGlobs := make([]glob.Glob, 0, len(required))
	for _, context := range required {
		if g, err := glob.Compile(context); err == nil {
			requiredGlobs = append(requiredGlobs, g)
		}
	}
	plan := checkRetry{wait: true}
	type tracedRun struct {
		run     *actions_model.ActionRun
		attempt int64
	}
	runs := map[int64]tracedRun{}
	for _, status := range statuses {
		if !status.State.IsFailure() && !status.State.IsError() && !status.State.IsWarning() {
			continue
		}
		if len(requiredGlobs) > 0 && !slices.ContainsFunc(requiredGlobs, func(g glob.Glob) bool { return g.Match(status.Context) }) {
			continue
		}
		runID, jobID, ok := status.ParseGiteaActionsTargetURL(ctx)
		if status.State.IsWarning() || status.CreatorID != user_model.ActionsUserID || !ok {
			return noRetry, nil
		}
		traced, has := runs[runID]
		if !has {
			run, err := actions_model.GetRunByRepoAndID(ctx, s.repo.ID, runID)
			if errors.Is(err, util.ErrNotExist) { // deleted, while its statuses stay
				return noRetry, nil
			} else if err != nil {
				return noRetry, err
			}
			if run.Event != webhook_module.HookEventMergeGroup || run.CommitSHA != entry.GroupHeadSHA || actions_service.MergeQueueLandingPayload(run) != nil {
				return noRetry, nil
			}
			traced = tracedRun{run: run, attempt: 1} // a legacy run has no attempt records
			if latest, has, err := run.GetLatestAttempt(ctx); err != nil {
				return noRetry, err
			} else if has {
				traced.attempt = latest.Attempt
			}
			runs[runID] = traced
		}
		run := traced.run
		job, err := actions_model.GetRunJobByRepoAndID(ctx, s.repo.ID, jobID)
		if errors.Is(err, util.ErrNotExist) {
			return noRetry, nil
		} else if err != nil {
			return noRetry, err
		}
		if job.RunID != run.ID {
			return noRetry, nil
		}
		if job.RunAttemptID != run.LatestAttemptID || !job.Status.IsDone() {
			continue // a newer attempt reran it, or its status hasn't caught up; that status follows
		}
		if traced.attempt > retries {
			return noRetry, nil
		}
		if !run.Status.IsDone() || slices.ContainsFunc(plan.reruns, func(r runRerun) bool { return r.run == run }) {
			continue // a run still going is rerun once it finishes, which schedules the queue
		}
		jobs, err := actions_model.GetLatestAttemptJobsByRun(ctx, run)
		if err != nil {
			return noRetry, err
		}
		failed := actions_service.GetFailedJobsForRerun(jobs)
		if len(failed) == 0 { // an empty list would rerun the whole run
			return noRetry, nil
		}
		if err := actions_service.ValidateRerun(ctx, run, s.repo, entry.Enqueuer, failed); errors.Is(err, util.ErrInvalidArgument) {
			return noRetry, nil // such as a disabled workflow or the instance's rerun limit
		} else if err != nil {
			return noRetry, err
		}
		plan.reruns = append(plan.reruns, runRerun{run, failed})
	}
	return plan, nil
}

// rerunFailedChecks restarts the candidate's check timeout once a rerun starts. It reports a run that couldn't be
// rerun, unless someone else started a new attempt of it, since the next pass would plan the same rerun again.
func (s *queueState) rerunFailedChecks(ctx context.Context, entry *QueueEntry, reruns []runRerun) (failed bool, _ error) {
	rerun := false
	for _, r := range reruns {
		attemptID := r.run.LatestAttemptID // an error after the rerun committed leaves the new attempt on r.run
		if _, err := rerunWorkflowRunJobs(ctx, s.repo, r.run, entry.Enqueuer, r.jobs); err != nil {
			log.Warn("Merge queue retry of run %d for pull request %d: %v", r.run.ID, entry.PullID, err)
			run, err := actions_model.GetRunByRepoAndID(ctx, s.repo.ID, r.run.ID)
			if err != nil && !errors.Is(err, util.ErrNotExist) {
				return false, err
			}
			failed = failed || run == nil || run.LatestAttemptID == attemptID
			continue
		}
		rerun = true
	}
	if !rerun {
		return failed, nil
	}
	entry.ChecksStartedUnix = timeutil.TimeStampNow()
	return failed, pull_model.UpdateMergeQueueEntry(ctx, entry.MergeQueueEntry)
}
