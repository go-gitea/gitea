// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mergequeue

import (
	"context"
	"slices"

	actions_model "gitea.dev/models/actions"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	pull_model "gitea.dev/models/pull"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/glob"
	"gitea.dev/modules/log"
	"gitea.dev/modules/timeutil"
	webhook_module "gitea.dev/modules/webhook"
	actions_service "gitea.dev/services/actions"
)

type checkRetry struct {
	wait   bool                                 // a retry is possible or already running
	reruns []*actions_model.ActionRun           // finished runs whose failed jobs to rerun
	reason issues_model.MergeQueueRemovalReason // when not waiting
}

// planCheckRetry traces each failed required status to the merge_group job that posted it. Anything else, such as an
// external status, or a run out of retries, can't be retried.
func (s *queueState) planCheckRetry(ctx context.Context, entry *QueueEntry, statuses []*git_model.CommitStatus, required []string) (checkRetry, error) {
	noRetry := checkRetry{reason: issues_model.MergeQueueRemovedChecksFailed}
	retries := int64(s.rule.MergeQueue.FailedCheckRetries)
	if retries == 0 {
		return noRetry, nil
	}
	if blocked, err := entry.IsBlocked(ctx, s.gitRepo, s.rule); err != nil || blocked {
		return checkRetry{reason: issues_model.MergeQueueRemovedNotMergeable}, err // a retry runs as the enqueuer, who may no longer merge
	}
	requiredGlobs := make([]glob.Glob, 0, len(required))
	for _, context := range required {
		if g, err := glob.Compile(context); err == nil {
			requiredGlobs = append(requiredGlobs, g)
		}
	}
	plan := checkRetry{wait: true}
	runs := map[int64]*actions_model.ActionRun{}
	for _, status := range statuses {
		if !status.State.IsFailure() && !status.State.IsError() {
			continue
		}
		if len(requiredGlobs) > 0 && !slices.ContainsFunc(requiredGlobs, func(g glob.Glob) bool { return g.Match(status.Context) }) {
			continue
		}
		runID, jobID, ok := status.ParseGiteaActionsTargetURL(ctx)
		if status.CreatorID != user_model.ActionsUserID || !ok {
			return noRetry, nil
		}
		run, has := runs[runID]
		if !has {
			var err error
			if run, err = actions_model.GetRunByRepoAndID(ctx, s.repo.ID, runID); err != nil {
				return noRetry, err
			}
			if run.Event != webhook_module.HookEventMergeGroup || run.CommitSHA != entry.GroupHeadSHA || actions_service.MergeQueueLandingPayload(run) != nil {
				return noRetry, nil
			}
			runs[runID] = run
		}
		job, err := actions_model.GetRunJobByRepoAndID(ctx, s.repo.ID, jobID)
		if err != nil {
			return noRetry, err
		}
		if job.RunID != run.ID {
			return noRetry, nil
		}
		if job.RunAttemptID != run.LatestAttemptID || !job.Status.IsDone() {
			continue // a newer attempt reran it, or its status hasn't caught up; that status follows
		}
		attempt := int64(1) // a legacy run has no attempt records
		if latest, has, err := run.GetLatestAttempt(ctx); err != nil {
			return noRetry, err
		} else if has {
			attempt = latest.Attempt
		}
		if attempt > retries {
			return noRetry, nil
		}
		if run.Status.IsDone() && !slices.Contains(plan.reruns, run) {
			plan.reruns = append(plan.reruns, run) // a run still going is rerun once it finishes, which schedules the queue
		}
	}
	return plan, nil
}

// rerunFailedChecks reports whether any run was rerun, so a candidate whose runs can't be is removed rather than stall.
func (s *queueState) rerunFailedChecks(ctx context.Context, entry *QueueEntry, runs []*actions_model.ActionRun) (bool, error) {
	rerun := false
	for _, run := range runs {
		jobs, err := actions_model.GetLatestAttemptJobsByRun(ctx, run)
		if err != nil {
			return false, err
		}
		failed := actions_service.GetFailedJobsForRerun(jobs)
		if len(failed) == 0 {
			continue // an empty list would rerun the whole run
		}
		if _, err := actions_service.RerunWorkflowRunJobs(ctx, s.repo, run, entry.Enqueuer, failed); err != nil {
			log.Warn("Merge queue retry of run %d for pull request %d: %v", run.ID, entry.PullID, err)
			continue
		}
		rerun = true
	}
	if !rerun {
		return false, nil
	}
	entry.ChecksStartedUnix = timeutil.TimeStampNow()
	return true, pull_model.UpdateMergeQueueEntry(ctx, entry.MergeQueueEntry)
}
