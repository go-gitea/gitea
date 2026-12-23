// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"

	"gitea.dev/models/db"
	"gitea.dev/modules/timeutil"

	"xorm.io/builder"
)

type ScheduleList []*ActionSchedule

type FindScheduleOptions struct {
	db.ListOptions
	RepoID  int64
	OwnerID int64
}

func (opts FindScheduleOptions) ToConds() builder.Cond {
	cond := builder.NewCond()
	if opts.RepoID > 0 {
		cond = cond.And(builder.Eq{"repo_id": opts.RepoID})
	}
	if opts.OwnerID > 0 {
		cond = cond.And(builder.Eq{"owner_id": opts.OwnerID})
	}

	return cond
}

func (opts FindScheduleOptions) ToOrders() string {
	return "`id` DESC"
}

// WorkflowSchedule is a scheduled workflow's cron specs and its next run.
type WorkflowSchedule struct {
	Specs []string
	Next  timeutil.TimeStamp
}

type workflowScheduleSpec struct {
	WorkflowID string
	Spec       string
	Next       timeutil.TimeStamp
}

// GetWorkflowSchedules returns the repo's scheduled workflows by workflow file name, read in one query.
func GetWorkflowSchedules(ctx context.Context, repoID int64) (map[string]*WorkflowSchedule, error) {
	var specs []*workflowScheduleSpec
	if err := db.GetEngine(ctx).Table("action_schedule_spec").
		Join("INNER", "action_schedule", "action_schedule.id = action_schedule_spec.schedule_id").
		Where("action_schedule_spec.repo_id = ?", repoID).
		Select("action_schedule.workflow_id, action_schedule_spec.spec, action_schedule_spec.next").
		OrderBy("action_schedule_spec.next, action_schedule_spec.id").
		Find(&specs); err != nil {
		return nil, err
	}

	schedules := make(map[string]*WorkflowSchedule)
	for _, spec := range specs {
		schedule, ok := schedules[spec.WorkflowID]
		if !ok {
			// the specs are ordered by their next run, so the first one of a workflow is its next run
			schedule = &WorkflowSchedule{Next: spec.Next}
			schedules[spec.WorkflowID] = schedule
		}
		schedule.Specs = append(schedule.Specs, spec.Spec)
	}
	return schedules, nil
}
