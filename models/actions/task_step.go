// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitea.dev/actionslib/pkg/protocol"
	runnerv1 "gitea.dev/actionslib/runner/v1"
	"gitea.dev/models/db"
	"gitea.dev/modules/container"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
)

// ActionTaskStep represents a step of ActionTask
type ActionTaskStep struct {
	ID        int64
	Name      string `xorm:"VARCHAR(255)"` // the step name, for display purpose only, it will be truncated if it is too long
	TaskID    int64  `xorm:"index unique(task_index)"`
	Index     int64  `xorm:"index unique(task_index)"`
	RepoID    int64  `xorm:"index"`
	Status    Status `xorm:"index"`
	LogIndex  int64
	LogLength int64
	Stage     int64 `xorm:"NOT NULL DEFAULT 0"` // a runnerv1.StepStage, unspecified for the steps parsed from the workflow file instead of reported by the runner
	Number    int64 `xorm:"NOT NULL DEFAULT 0"` // the index in the workflow file of the step a PRE, MAIN or POST stage belongs to
	// CompositePath is the reported composite_path joined by dots, the indexes of a step of a composite action in each enclosing composite action
	CompositePath string `xorm:"VARCHAR(255) NOT NULL DEFAULT ''"`
	Started       timeutil.TimeStamp
	Stopped       timeutil.TimeStamp
	Created       timeutil.TimeStamp `xorm:"created"`
	Updated       timeutil.TimeStamp `xorm:"updated"`
}

func (step *ActionTaskStep) Duration() time.Duration {
	return calculateDuration(step.Started, step.Stopped, step.Status, step.Updated)
}

// StepStage returns the stored stage, which can be one added to the enum after this Gitea version
func (step *ActionTaskStep) StepStage() runnerv1.StepStage {
	return runnerv1.StepStage(step.Stage)
}

// IsReported reports whether the runner reported the step instead of Gitea parsing it from the workflow file.
func (step *ActionTaskStep) IsReported() bool {
	return step.StepStage() != runnerv1.StepStage_STEP_STAGE_UNSPECIFIED
}

// WorkflowStepIndex returns the index of the step in the workflow file, or -1 for a step that is not written there.
func (step *ActionTaskStep) WorkflowStepIndex() int64 {
	switch step.StepStage() {
	case runnerv1.StepStage_STEP_STAGE_UNSPECIFIED:
		return step.Index
	case runnerv1.StepStage_STEP_STAGE_MAIN:
		if step.CompositePath == "" {
			return step.Number
		}
	}
	return -1
}

// CompositeDepth returns how many composite actions enclose the step, 0 for a step of the workflow file.
func (step *ActionTaskStep) CompositeDepth() int {
	if step.CompositePath == "" {
		return 0
	}
	return strings.Count(step.CompositePath, ".") + 1
}

func (step *ActionTaskStep) reportedKey() reportedStepKey {
	return reportedStepKey{step.StepStage(), step.Number, step.CompositePath}
}

func formatCompositePath(path []int64) string {
	parts := make([]string, len(path))
	for i, v := range path {
		parts[i] = strconv.FormatInt(v, 10)
	}
	return strings.Join(parts, ".")
}

func init() {
	db.RegisterModel(new(ActionTaskStep))
}

func GetTaskStepsByTaskID(ctx context.Context, taskID int64) ([]*ActionTaskStep, error) {
	var steps []*ActionTaskStep
	return steps, db.GetEngine(ctx).Where("task_id=?", taskID).OrderBy("`index` ASC").Find(&steps)
}

// applyState applies the state the runner reported for the step, nil meaning it reported none.
func (step *ActionTaskStep) applyState(state *runnerv1.StepState, now timeutil.TimeStamp) {
	var result runnerv1.Result
	if state != nil {
		result = state.Result
		step.LogIndex = state.LogIndex
		step.LogLength = state.LogLength
		if step.Started == 0 && state.StartedAt != nil {
			step.Started = now
		}
	}
	if result != runnerv1.Result_RESULT_UNSPECIFIED {
		step.Status = StatusFromResult(result)
		step.Stopped = util.IfZero(step.Stopped, now)
	} else if step.Started != 0 {
		step.Status = StatusRunning
	}
}

// stop finishes a step that had not finished when its task stopped
func (step *ActionTaskStep) stop(status Status, now timeutil.TimeStamp) {
	if step.Status.IsDone() {
		return
	}
	step.Status = status
	step.Started = util.IfZero(step.Started, now)
	step.Stopped = now
}

const (
	// maxReportedSteps bounds the steps a runner can make Gitea store for one task.
	maxReportedSteps = protocol.MaxReportedSteps
	// maxCompositeDepth bounds the nesting of composite actions shown as steps, keeping CompositePath short.
	maxCompositeDepth = protocol.MaxCompositeDepth
)

type reportedStepKey struct {
	stage  runnerv1.StepStage
	number int64
	path   string // the CompositePath
}

func reportedKeyOf(v *runnerv1.StepState) reportedStepKey {
	return reportedStepKey{v.Stage, v.Number, formatCompositePath(v.CompositePath)}
}

func validateReportedSteps(steps []*runnerv1.StepState) error {
	if len(steps) > maxReportedSteps {
		return fmt.Errorf("%d steps exceed the limit of %d", len(steps), maxReportedSteps)
	}
	seen := make(container.Set[reportedStepKey], len(steps))
	for i, v := range steps {
		if v.Stage <= runnerv1.StepStage_STEP_STAGE_UNSPECIFIED { // a stage added later is shown by its name
			return fmt.Errorf("step %d has invalid stage %d", i, v.Stage)
		}
		if v.Id != int64(i) || v.Number < 0 || v.LogIndex < 0 || v.LogLength < 0 {
			return fmt.Errorf("step %d has invalid id %d, number %d or log range %d+%d", i, v.Id, v.Number, v.LogIndex, v.LogLength)
		}
		if len(v.CompositePath) > maxCompositeDepth || slices.ContainsFunc(v.CompositePath, func(n int64) bool { return n < 0 }) {
			return fmt.Errorf("step %d has invalid composite path %v", i, v.CompositePath)
		}
		key := reportedKeyOf(v)
		if len(v.CompositePath) > 0 && !seen.Contains(reportedStepKey{v.Stage, v.Number, formatCompositePath(v.CompositePath[:len(v.CompositePath)-1])}) {
			return fmt.Errorf("step %d of a composite action does not follow its enclosing step", i)
		}
		if !seen.Add(key) {
			return fmt.Errorf("step %d duplicates stage %s of number %d at composite path %q", i, v.Stage, v.Number, key.path)
		}
	}
	return nil
}

// updateReportedSteps replaces the steps of the task with the ones the runner reported.
// A step keeps its times and status when the runner reports it again at another position.
func updateReportedSteps(ctx context.Context, task *ActionTask, reported []*runnerv1.StepState, now timeutil.TimeStamp) error {
	e := db.GetEngine(ctx)
	sameLayout := len(task.Steps) == len(reported)
	for i := 0; sameLayout && i < len(reported); i++ {
		step := task.Steps[i]
		sameLayout = step.IsReported() && step.reportedKey() == reportedKeyOf(reported[i])
	}

	if sameLayout {
		for i, step := range task.Steps {
			step.Name = util.EllipsisDisplayString(reported[i].Name, 255)
			step.applyState(reported[i], now)
			if task.Status.IsDone() {
				step.stop(task.Status, now)
			}
			if _, err := e.ID(step.ID).Update(step); err != nil {
				return err
			}
		}
		return nil
	}

	known := make(map[reportedStepKey]*ActionTaskStep, len(task.Steps))
	for _, step := range task.Steps {
		if step.IsReported() {
			known[step.reportedKey()] = step
		}
	}
	steps := make([]*ActionTaskStep, len(reported))
	for i, v := range reported {
		key := reportedKeyOf(v)
		step := &ActionTaskStep{
			Name:          util.EllipsisDisplayString(v.Name, 255),
			TaskID:        task.ID,
			Index:         int64(i),
			RepoID:        task.RepoID,
			Stage:         int64(key.stage),
			Number:        key.number,
			CompositePath: key.path,
			Status:        StatusWaiting,
		}
		if old, ok := known[key]; ok {
			step.Status, step.Started, step.Stopped = old.Status, old.Started, old.Stopped
		}
		step.applyState(v, now)
		if task.Status.IsDone() {
			step.stop(task.Status, now)
		}
		steps[i] = step
	}
	if _, err := e.Delete(&ActionTaskStep{TaskID: task.ID}); err != nil {
		return err
	}
	if _, err := e.Insert(steps); err != nil {
		return err
	}
	task.Steps = steps
	return nil
}
