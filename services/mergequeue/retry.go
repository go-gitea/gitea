// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mergequeue

import (
	"context"
	"errors"
	"slices"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	pull_model "gitea.dev/models/pull"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	webhook_module "gitea.dev/modules/webhook"
	actions_service "gitea.dev/services/actions"
)

// retryFailedChecks reruns the failed jobs of the candidate's merge_group workflow runs and reports whether the queue
// should wait for them instead of removing the entry. A run that is still going is waited for, since only a finished
// run can be rerun. A failure no run accounts for, such as an external status, or a run out of retries, removes it.
func (s *queueState) retryFailedChecks(ctx context.Context, entry *QueueEntry) (bool, error) {
	retries := s.rule.MergeQueue.RetryFailedChecks
	if retries == 0 {
		return false, nil
	}
	runs, err := db.Find[actions_model.ActionRun](ctx, actions_model.FindRunOptions{RepoID: s.repo.ID, CommitSHA: entry.GroupHeadSHA, TriggerEvent: webhook_module.HookEventMergeGroup})
	if err != nil {
		return false, err
	}
	runs = slices.DeleteFunc(runs, func(run *actions_model.ActionRun) bool { return actions_service.MergeQueueLandingPayload(run) != nil })
	jobs, err := actions_model.GetLatestAttemptJobsByRuns(ctx, runs)
	if err != nil {
		return false, err
	}
	type failedRun struct {
		run  *actions_model.ActionRun
		jobs []*actions_model.ActionRunJob
	}
	var failed []failedRun
	for _, run := range runs {
		failedJobs := actions_service.GetFailedJobsForRerun(jobs[run.ID])
		if len(failedJobs) == 0 {
			continue
		}
		attempt := int64(1) // a legacy run has no attempt records
		if latest, has, err := run.GetLatestAttempt(ctx); err != nil {
			return false, err
		} else if has {
			attempt = latest.Attempt
		}
		if attempt > int64(retries) {
			return false, nil
		}
		failed = append(failed, failedRun{run, failedJobs})
	}
	if len(failed) == 0 {
		return false, nil
	}
	rerun := false
	for _, f := range failed {
		if !f.run.Status.IsDone() {
			continue
		}
		if _, err := actions_service.RerunWorkflowRunJobs(ctx, s.repo, f.run, entry.Enqueuer, f.jobs); errors.Is(err, util.ErrInvalidArgument) {
			return false, nil // such as a disabled workflow or the instance's rerun limit
		} else if err != nil {
			return false, err
		}
		rerun = true
	}
	if rerun {
		entry.State, entry.ChecksStartedUnix = pull_model.MergeQueueStateAwaitingChecks, timeutil.TimeStampNow()
		if err := pull_model.UpdateMergeQueueEntry(ctx, entry.MergeQueueEntry); err != nil {
			return false, err
		}
	}
	return true, nil
}
