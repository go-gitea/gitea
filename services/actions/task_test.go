// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"testing"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/actions/jobparser"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTryPickTaskThrottled(t *testing.T) {
	sem := taskPickLimiter()

	// Saturate every assignment slot so the next attempt must be throttled.
	for range cap(sem) {
		sem <- struct{}{}
	}
	defer func() {
		for range cap(sem) {
			<-sem
		}
	}()

	// No DB access happens on the throttled path, so this is safe without fixtures.
	task, ok, throttled, err := TryPickTask(t.Context(), &actions_model.ActionRunner{})
	require.NoError(t, err)
	assert.Nil(t, task)
	assert.False(t, ok)
	assert.True(t, throttled)
}

// TestReleaseTaskForRunnerCleanup verifies the cleanup used by PickTask releases a claimed task through a
// fresh context. PickTask reaches this path when the request context is already canceled, and on
// PostgreSQL/MySQL a DB transaction on a canceled context fails immediately; reusing it would strand the
// claimed job in running state, so the cleanup must not use the request context.
func TestReleaseTaskForRunnerCleanup(t *testing.T) {
	defer test.MockVariableValue(&EmitJobsIfReadyByRun, func(int64) error { return nil })()
	require.NoError(t, unittest.PrepareTestDatabase())

	run := &actions_model.ActionRun{
		Title: "cleanup-run", RepoID: 1, OwnerID: 2, WorkflowID: "test.yaml",
		TriggerUserID: 2, Ref: "refs/heads/main",
		CommitSHA: "c2d72f548424103f01ee1dc02889c1e2bff816b0", Event: "push", TriggerEvent: "push",
		Status: actions_model.StatusWaiting,
	}
	require.NoError(t, db.Insert(t.Context(), run))
	job := &actions_model.ActionRunJob{
		RunID: run.ID, RepoID: run.RepoID, OwnerID: run.OwnerID, CommitSHA: run.CommitSHA,
		Name: "cleanup-job", Attempt: 1, JobID: "cleanup-job", Status: actions_model.StatusWaiting,
		RunsOn:          []string{"ubuntu-latest"},
		WorkflowPayload: []byte("on: push\njobs:\n  cleanup-job:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo hi\n"),
	}
	require.NoError(t, db.Insert(t.Context(), job))
	runner := &actions_model.ActionRunner{Name: "cleanup-runner", AgentLabels: []string{"ubuntu-latest"}, Ephemeral: true}
	runner.GenerateAndFillToken()
	require.NoError(t, db.Insert(t.Context(), runner))

	task, _, err := actions_model.CreateTaskForRunner(t.Context(), runner)
	require.NoError(t, err)
	require.NotNil(t, task)
	require.Equal(t, actions_model.StatusRunning, unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunJob{ID: job.ID}).Status)

	// the cleanup helper uses its own context, so the claimed job is returned to the waiting queue
	releaseTaskForRunnerCleanup(task, nil)
	released := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunJob{ID: job.ID})
	assert.Equal(t, actions_model.StatusWaiting, released.Status)
	assert.Zero(t, released.TaskID)
	unittest.AssertNotExistsBean(t, &actions_model.ActionTask{ID: task.ID})

	require.NoError(t, db.Insert(t.Context(), &actions_model.ActionRunJob{
		RunID: run.ID, RepoID: run.RepoID, OwnerID: run.OwnerID, CommitSHA: run.CommitSHA,
		Name: "caller", Attempt: 1, JobID: "caller", Status: actions_model.StatusSuccess,
		IsReusableCaller: true, IsExpanded: true,
		ReusableWorkflowContent: []byte(`on: {workflow_call: {outputs: {bad: {value: "${{ fromJSON('x') }}"}}}}`),
	}))
	nextJob := *job
	nextJob.ID, nextJob.JobID, nextJob.Name = 0, "next", "next"
	nextJob.WorkflowPayload = []byte("on: push\njobs: {next: {runs-on: ubuntu-latest, steps: [{run: echo hi}]}}")
	require.NoError(t, db.Insert(t.Context(), &nextJob))
	job.Needs = []string{"caller"}
	_, err = actions_model.UpdateRunJob(t.Context(), job, nil, "needs")
	require.NoError(t, err)

	_, ok, err := PickTask(t.Context(), runner)
	require.ErrorIs(t, err, util.ErrInvalidArgument)
	assert.False(t, ok)
	assert.Equal(t, actions_model.StatusFailure, unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunJob{ID: job.ID}).Status)
	unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunJobSummary{JobID: job.ID})

	_, ok, err = PickTask(t.Context(), runner)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, actions_model.StatusRunning, unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunJob{ID: nextJob.ID}).Status)
}

func TestRunnerWorkflowPayload(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	for _, tc := range []struct {
		repoID, sourceRepoID int64
		sha, want            string
	}{
		{1, 1, "abc", "$/.gitea/actions/build"},
		{1, 1, "def", "self:user2/repo1/.gitea/actions/build@abc"},
		{2, 1, "abc", "self:user2/repo1/.gitea/actions/build@abc"},
		{2, 0, "abc", "$/.gitea/actions/build"},
	} {
		payload, err := runnerWorkflowPayload(t.Context(), &actions_model.ActionRunJob{
			JobID:                   "build",
			RepoID:                  tc.repoID,
			Run:                     &actions_model.ActionRun{RepoID: tc.repoID, CommitSHA: tc.sha},
			WorkflowSourceRepoID:    tc.sourceRepoID,
			WorkflowSourceCommitSHA: "abc",
			WorkflowPayload:         []byte("name: ci\njobs:\n  build:\n    if: false\n    steps:\n      - uses: $/.gitea/actions/build\n"),
		})
		require.NoError(t, err)

		swf, parsedJob, err := jobparser.ParseRawSingleWorkflow(payload)
		require.NoError(t, err)
		assert.Equal(t, "ci", swf.Name)
		assert.Equal(t, "always()", parsedJob.If.Value)
		assert.Equal(t, tc.want, parsedJob.Steps[0].Uses)
	}
}
