// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"fmt"

	"gitea.dev/models/db"

	"xorm.io/builder"
	"xorm.io/xorm"
)

// JobQueueOptions scopes the job queue to a repo, an owner or, when both are zero, the instance.
type JobQueueOptions struct {
	RepoID  int64
	OwnerID int64
	Status  Status
}

func (opts JobQueueOptions) session(ctx context.Context) *xorm.Session {
	// a reusable-workflow caller only tracks its children, it never occupies a runner itself
	sess := db.GetEngine(ctx).Table("action_run_job").Where(builder.Eq{"`action_run_job`.is_reusable_caller": false})
	if opts.RepoID > 0 {
		sess = sess.And(builder.Eq{"`action_run_job`.repo_id": opts.RepoID})
	}
	if opts.OwnerID > 0 {
		sess = sess.And(builder.In("`action_run_job`.repo_id", builder.Select("id").From("repository").Where(builder.Eq{"owner_id": opts.OwnerID})))
	}
	return sess.And(opts.statusCond())
}

func (opts JobQueueOptions) statusCond() builder.Cond {
	const statusCol = "`action_run_job`.status"
	queuedJobsCond := builder.Eq{statusCol: StatusWaiting, "`action_run_job`.task_id": 0}

	// Build per query because builder.In rewrites its arguments while rendering.
	// a cancelling job still occupies its runner
	runningJobsCond := builder.In(statusCol, StatusRunning, StatusCancelling)
	switch opts.Status {
	case StatusRunning:
		return runningJobsCond
	case StatusWaiting:
		return queuedJobsCond
	default:
		eligible := builder.Or(runningJobsCond, queuedJobsCond)
		if opts.RepoID > 0 {
			// The OR alone can leave SQLite scanning every job in the repository.
			return builder.And(builder.In(statusCol, StatusWaiting, StatusRunning, StatusCancelling), eligible)
		}
		return eligible
	}
}

// active jobs first by start time, then queued jobs in pickup order
var jobQueueOrderBy = fmt.Sprintf(
	"CASE WHEN `action_run_job`.status IN (%d, %d) THEN 0 ELSE 1 END ASC, CASE WHEN `action_run_job`.status IN (%d, %d) THEN `action_run_job`.started ELSE 0 END ASC, `action_run_job`.run_attempt_id ASC, `action_run_job`.id ASC",
	StatusRunning, StatusCancelling, StatusRunning, StatusCancelling)

// FindJobQueueJobs returns one page of the job queue and its total count.
func FindJobQueueJobs(ctx context.Context, opts JobQueueOptions, page, pageSize int) ([]*ActionRunJob, int64, error) {
	total, err := opts.session(ctx).Count(new(ActionRunJob))
	if err != nil || total == 0 {
		return nil, total, err
	}

	// Auto-refresh can shrink the queue under a user still on page 2; show the last page instead of empty.
	page = min(page, int((total+int64(pageSize)-1)/int64(pageSize)))

	jobs := make([]*ActionRunJob, 0, pageSize)
	return jobs, total, opts.session(ctx).
		Cols("`action_run_job`.id", "`action_run_job`.repo_id", "`action_run_job`.name", "`action_run_job`.status", // skip the payload columns
			"`action_run_job`.run_id", "`action_run_job`.runs_on", "`action_run_job`.runs_on_group", "`action_run_job`.updated", "`action_run_job`.started", "`action_run_job`.task_id").
		OrderBy(jobQueueOrderBy).
		Limit(pageSize, (page-1)*pageSize).
		Find(&jobs)
}

// JobQueueFilterRepoIDs returns up to limit ids of the repositories with queued or running jobs.
func JobQueueFilterRepoIDs(ctx context.Context, limit int) ([]int64, error) {
	var ids []int64
	return ids, JobQueueOptions{}.session(ctx).Distinct("`action_run_job`.repo_id").Limit(limit).Find(&ids)
}
