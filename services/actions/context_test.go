// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	act_model "gitea.dev/actionslib/pkg/model"
	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	actions_module "gitea.dev/modules/actions"
	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	webhook_module "gitea.dev/modules/webhook"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEvaluateRunConcurrency_RunIDFallback(t *testing.T) {
	// Unit-level check that EvaluateRunConcurrencyFillModel resolves github.run_id from run.ID.
	// The full-flow regression (run.ID non-zero by evaluation time) is TestPrepareRunAndInsert_ExpressionsSeeRunID.
	assert.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	runA := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRun{ID: 791})
	runB := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRun{ID: 792})

	attemptA := &actions_model.ActionRunAttempt{RepoID: runA.RepoID, RunID: runA.ID, Attempt: 1}
	attemptB := &actions_model.ActionRunAttempt{RepoID: runB.RepoID, RunID: runB.ID, Attempt: 1}

	expr := &act_model.RawConcurrency{
		Group:            "${{ github.workflow }}-${{ github.head_ref || github.run_id }}",
		CancelInProgress: "True",
	}

	assert.NoError(t, EvaluateRunConcurrencyFillModel(ctx, runA, attemptA, expr, nil, nil))
	assert.NoError(t, EvaluateRunConcurrencyFillModel(ctx, runB, attemptB, expr, nil, nil))

	assert.True(t, attemptA.ConcurrencyCancel)
	assert.Contains(t, attemptA.ConcurrencyGroup, "791")
	assert.Contains(t, attemptB.ConcurrencyGroup, "792")
	assert.NotEqual(t, attemptA.ConcurrencyGroup, attemptB.ConcurrencyGroup)

	t.Run("preserves 255 runes and normalizes case before bounding longer groups", func(t *testing.T) {
		evaluateGroup := func(group string) string {
			require.NoError(t, EvaluateRunConcurrencyFillModel(ctx, runA, attemptA, &act_model.RawConcurrency{Group: group}, nil, nil))
			return attemptA.ConcurrencyGroup
		}
		group := strings.Repeat("界", 255)
		assert.Equal(t, group, evaluateGroup(group))
		boundedGroup := evaluateGroup(group + "a")
		assert.LessOrEqual(t, utf8.RuneCountInString(boundedGroup), 255)
		assert.Equal(t, boundedGroup, evaluateGroup(group+"A"))
		assert.NotEqual(t, boundedGroup, evaluateGroup(group+"b"))
	})
}

func TestPrepareRunAndInsert_ExpressionsSeeRunID(t *testing.T) {
	// Regression for the cross-branch concurrency leak: github.run_id must be available during both
	// jobparser.Parse (run-name) and concurrency evaluation; inserting run after either leaves run.ID at 0.
	assert.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	content := []byte(`name: cross-branch
run-name: "Run ${{ github.run_id }}"
on: push
concurrency:
  group: group-${{ github.run_id }}
  cancel-in-progress: true
jobs:
  hello:
    runs-on: ubuntu-latest
    steps:
      - run: echo hi
`)

	run := &actions_model.ActionRun{
		Title:             "before parse",
		RepoID:            4,
		OwnerID:           1,
		WorkflowID:        "expr-runid.yaml",
		TriggerUserID:     1,
		Ref:               "refs/heads/master",
		CommitSHA:         "c2d72f548424103f01ee1dc02889c1e2bff816b0",
		Event:             "push",
		TriggerEvent:      "push",
		EventPayload:      "{}",
		WorkflowRepoID:    4,
		WorkflowCommitSHA: "c2d72f548424103f01ee1dc02889c1e2bff816b0",
	}
	require.NoError(t, PrepareRunAndInsert(ctx, content, run, nil))
	require.Positive(t, run.ID)

	persisted := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRun{ID: run.ID})
	runIDStr := strconv.FormatInt(run.ID, 10)
	assert.Equal(t, "Run "+runIDStr, persisted.Title)
	// ConcurrencyGroup lives on the latest attempt after migration v331.
	require.Positive(t, persisted.LatestAttemptID)
	attempt := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunAttempt{ID: persisted.LatestAttemptID})
	assert.Equal(t, "group-"+runIDStr, attempt.ConcurrencyGroup)
	// Rerun reads raw_concurrency from the DB to re-evaluate the group;
	// see services/actions/rerun.go. Must survive the insert.
	assert.NotEmpty(t, persisted.RawConcurrency)
}

func TestPrepareRunAndInsert_JobIfAndRunsOn(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&EmitJobsIfReadyByRun, func(int64) error { return nil })()

	run := insertMaxParallelRun(t, `on: push
jobs:
  start:
    if: github.event_name == 'push'
    runs-on: {group: gpu, labels: ubuntu-latest}
    steps:
      - run: echo
  skip:
    if: github.event_name != 'push'
    runs-on: ubuntu-latest
    concurrency: skip
    steps:
      - run: echo
  skip-caller:
    if: false
    uses: ./.gitea/workflows/callee.yml
  invalid:
    if: fromJSON('{')
    runs-on: ubuntu-latest
    steps:
      - run: echo
  unset-runs-on:
    runs-on: ${{ vars.UNSET }}
    steps:
      - run: echo
`, false)

	jobs := map[string]*actions_model.ActionRunJob{}
	for _, job := range runJobs(t, run.ID, run.LatestAttemptID) {
		jobs[job.JobID] = job
	}
	assert.Equal(t, actions_model.StatusWaiting, jobs["start"].Status)
	assert.Equal(t, []string{"ubuntu-latest", "group: gpu"}, jobs["start"].RunsOnDisplay())
	assert.Equal(t, actions_model.StatusSkipped, jobs["skip"].Status)
	assert.False(t, jobs["skip"].IsConcurrencyEvaluated)
	assert.Equal(t, actions_model.StatusSkipped, jobs["skip-caller"].Status)
	assert.Equal(t, actions_model.StatusSkipped, jobs["invalid"].Status)
	assert.Equal(t, actions_model.StatusFailure, jobs["unset-runs-on"].Status)
	for id, key := range map[string]string{"invalid": "if", "unset-runs-on": "runs-on"} {
		summary, err := actions_model.GetActionRunJobSummary(t.Context(), run.RepoID, run.ID, run.LatestAttemptID, jobs[id].ID, 0)
		require.NoError(t, err)
		assert.Contains(t, summary.Content, "Error when evaluating `"+key+"` for job `"+id+"`")
	}
}

func TestComputeReusableCallerOutputs(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	var nextRunIndex int64 = 9001
	insertRun := func(t *testing.T, workflowID string) *actions_model.ActionRun {
		t.Helper()
		run := &actions_model.ActionRun{
			Title:         "reusable-out",
			RepoID:        4,
			Index:         nextRunIndex,
			OwnerID:       1,
			WorkflowID:    workflowID,
			TriggerUserID: 1,
			Ref:           "refs/heads/master",
			CommitSHA:     "c2d72f548424103f01ee1dc02889c1e2bff816b0",
			Event:         "push",
			TriggerEvent:  "push",
			EventPayload:  "{}",
			Status:        actions_model.StatusSuccess,
		}
		nextRunIndex++
		require.NoError(t, db.Insert(ctx, run))
		return run
	}

	insertCaller := func(t *testing.T, run *actions_model.ActionRun, jobID string, parentID int64, content, callPayload string) *actions_model.ActionRunJob {
		t.Helper()
		job := &actions_model.ActionRunJob{
			RunID:                   run.ID,
			RepoID:                  run.RepoID,
			OwnerID:                 run.OwnerID,
			CommitSHA:               run.CommitSHA,
			Name:                    jobID,
			JobID:                   jobID,
			Attempt:                 1,
			Status:                  actions_model.StatusSuccess,
			ParentJobID:             parentID,
			IsReusableCaller:        true,
			IsExpanded:              true,
			ReusableWorkflowContent: []byte(content),
			CallPayload:             callPayload,
		}
		require.NoError(t, db.Insert(ctx, job))
		return job
	}

	// Each call to insertChildJobAndTask with non-empty outputs allocates a fresh TaskID
	// so its action_task_output rows stay isolated per subtest.
	var nextTaskID int64 = 90001
	insertChildJobAndTask := func(t *testing.T, run *actions_model.ActionRun, jobID string, parentID int64, outputs map[string]string) *actions_model.ActionRunJob {
		t.Helper()
		var taskID int64
		if len(outputs) > 0 {
			taskID = nextTaskID
			nextTaskID++
		}
		job := &actions_model.ActionRunJob{
			RunID:       run.ID,
			RepoID:      run.RepoID,
			OwnerID:     run.OwnerID,
			CommitSHA:   run.CommitSHA,
			Name:        jobID,
			JobID:       jobID,
			Attempt:     1,
			Status:      actions_model.StatusSuccess,
			ParentJobID: parentID,
			TaskID:      taskID,
		}
		require.NoError(t, db.Insert(ctx, job))
		for k, v := range outputs {
			require.NoError(t, db.Insert(ctx, &actions_model.ActionTaskOutput{
				TaskID:      taskID,
				OutputKey:   k,
				OutputValue: v,
			}))
		}
		return job
	}

	// childrenByParentOfRun returns the run's jobs indexed by ParentJobID, the shape computeReusableCallerOutputs expects.
	childrenByParentOfRun := func(t *testing.T, runID int64) map[int64][]*actions_model.ActionRunJob {
		t.Helper()
		all, err := db.Find[actions_model.ActionRunJob](ctx, actions_model.FindRunJobOptions{RunID: runID})
		require.NoError(t, err)
		index := make(map[int64][]*actions_model.ActionRunJob)
		for _, j := range all {
			if j.ParentJobID != 0 {
				index[j.ParentJobID] = append(index[j.ParentJobID], j)
			}
		}
		return index
	}

	t.Run("returns empty when callee declares no outputs", func(t *testing.T) {
		run := insertRun(t, "no-outputs.yaml")
		caller := insertCaller(t, run, "caller", 0, `on:
  workflow_call:
    outputs: {}
`, "")
		out, err := computeReusableCallerOutputs(ctx, caller, childrenByParentOfRun(t, run.ID))
		require.NoError(t, err)
		assert.Empty(t, out)
	})

	t.Run("unexpanded (skipped) caller yields empty outputs without error", func(t *testing.T) {
		run := insertRun(t, "skipped-caller.yaml")
		// A reusable caller skipped before expansion: IsExpanded=false, empty ReusableWorkflowContent, no children.
		caller := &actions_model.ActionRunJob{
			RunID:            run.ID,
			RepoID:           run.RepoID,
			OwnerID:          run.OwnerID,
			CommitSHA:        run.CommitSHA,
			Name:             "caller",
			JobID:            "caller",
			Attempt:          1,
			Status:           actions_model.StatusSkipped,
			IsReusableCaller: true,
			IsExpanded:       false,
		}
		require.NoError(t, db.Insert(ctx, caller))
		out, err := computeReusableCallerOutputs(ctx, caller, childrenByParentOfRun(t, run.ID))
		require.NoError(t, err)
		assert.Empty(t, out)
	})

	t.Run("literal output value passes through", func(t *testing.T) {
		run := insertRun(t, "literal-out.yaml")
		caller := insertCaller(t, run, "caller", 0, `on:
  workflow_call:
    outputs:
      hello:
        value: world
`, "")
		out, err := computeReusableCallerOutputs(ctx, caller, childrenByParentOfRun(t, run.ID))
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"hello": "world"}, out)
	})

	t.Run("output expression reads child task outputs", func(t *testing.T) {
		run := insertRun(t, "child-out.yaml")
		caller := insertCaller(t, run, "caller", 0, `on:
  workflow_call:
    outputs:
      result:
        value: ${{ jobs.child.outputs.foo }}
`, "")
		insertChildJobAndTask(t, run, "child", caller.ID, map[string]string{"foo": "bar"})

		out, err := computeReusableCallerOutputs(ctx, caller, childrenByParentOfRun(t, run.ID))
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"result": "bar"}, out)
	})

	t.Run("CallPayload and dispatch inputs reachable in output expression", func(t *testing.T) {
		run := insertRun(t, "payload-out.yaml")
		run.Event, run.EventPayload = "workflow_dispatch", `{"inputs":{"target":"prod"}}`
		require.NoError(t, actions_model.UpdateRun(ctx, run, "event", "event_payload"))
		payload, err := json.Marshal(api.WorkflowCallPayload{
			Inputs: map[string]any{"env": "staging"},
		})
		require.NoError(t, err)
		caller := insertCaller(t, run, "caller", 0, `on:
  workflow_call:
    inputs:
      env:
        type: string
    outputs:
      env:
        value: ${{ inputs.env }}
      target:
        value: ${{ inputs.target }}
`, string(payload))
		caller.WorkflowPayload = []byte("on: {workflow_dispatch: {inputs: {target: {type: string}}}}\njobs:\n  caller:\n    uses: ./.gitea/workflows/callee.yml\n")
		_, err = actions_model.UpdateRunJob(ctx, caller, nil, "workflow_payload")
		require.NoError(t, err)

		out, err := computeReusableCallerOutputs(ctx, caller, childrenByParentOfRun(t, run.ID))
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"env": "staging", "target": "prod"}, out)
	})

	t.Run("nested caller outputs propagate to outer", func(t *testing.T) {
		run := insertRun(t, "nested-out.yaml")
		outer := insertCaller(t, run, "outer", 0, `on:
  workflow_call:
    outputs:
      bubbled:
        value: ${{ jobs.inner.outputs.up }}
`, "")
		inner := insertCaller(t, run, "inner", outer.ID, `on:
  workflow_call:
    outputs:
      up:
        value: ${{ jobs.leaf.outputs.foo }}
`, "")
		insertChildJobAndTask(t, run, "leaf", inner.ID, map[string]string{"foo": "bubble-value"})

		out, err := computeReusableCallerOutputs(ctx, outer, childrenByParentOfRun(t, run.ID))
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"bubbled": "bubble-value"}, out)
	})

	t.Run("matrix children combine outputs by completion order while ignoring empty values", func(t *testing.T) {
		run := insertRun(t, "matrix-out.yaml")
		caller := insertCaller(t, run, "caller", 0, `on:
  workflow_call:
    outputs:
      foo:
        value: ${{ jobs.matrix.outputs.foo }}
      bar:
        value: ${{ jobs.matrix.outputs.bar }}
`, "")
		later := insertChildJobAndTask(t, run, "matrix", caller.ID, map[string]string{"foo": "latest", "bar": "kept"})
		earlier := insertChildJobAndTask(t, run, "matrix", caller.ID, map[string]string{"foo": "earlier"})
		empty := insertChildJobAndTask(t, run, "matrix", caller.ID, map[string]string{"foo": ""})
		later.Stopped, earlier.Stopped, empty.Stopped = 200, 100, 300

		out, err := computeReusableCallerOutputs(ctx, caller, map[int64][]*actions_model.ActionRunJob{caller.ID: {later, earlier, empty}})
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"foo": "latest", "bar": "kept"}, out)
	})
}

func TestFindTaskNeeds(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	task := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionTask{ID: 51})
	job := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunJob{ID: task.JobID})

	ret, _, err := FindTaskNeeds(t.Context(), job)
	assert.NoError(t, err)
	assert.Len(t, ret, 1)
	assert.Contains(t, ret, "job1")
	assert.Len(t, ret["job1"].Outputs, 2)
	assert.Equal(t, "abc", ret["job1"].Outputs["output_a"])
	assert.Equal(t, "bbb", ret["job1"].Outputs["output_b"])
}

func TestGenerateGiteaContext(t *testing.T) {
	payload := api.PullRequestPayload{
		PullRequest: &api.PullRequest{
			Base: &api.PRBranchInfo{Ref: "release", Sha: "base-sha"},
			Head: &api.PRBranchInfo{Sha: "head-sha"},
		},
	}
	payloadBytes, err := json.Marshal(payload)
	assert.NoError(t, err)

	run := &actions_model.ActionRun{
		Event:             webhook_module.HookEventPullRequest,
		TriggerEvent:      actions_module.GithubEventPullRequestTarget,
		EventPayload:      string(payloadBytes),
		TriggerUser:       &user_model.User{Name: "test-user"},
		Repo:              &repo_model.Repository{Name: "test-repo", OwnerName: "test-owner"},
		CommitSHA:         "head-sha",
		WorkflowCommitSHA: "default-sha",
		WorkflowRef:       "refs/heads/main",
	}

	giteaCtx := GenerateGiteaContext(t.Context(), run, nil, nil)
	assert.Equal(t, "refs/heads/main", giteaCtx["ref"])
	assert.Equal(t, "main", giteaCtx["ref_name"])
	assert.Equal(t, "default-sha", giteaCtx["sha"])
	assert.Equal(t, "release", giteaCtx["base_ref"])

	run.WorkflowRef = ""
	_, _, ref, sha := runRefs(run)
	assert.Equal(t, [2]string{"refs/heads/release", "base-sha"}, [2]string{ref, sha})

	run.TriggerEvent, run.Ref = actions_module.GithubEventPullRequest, "refs/pull/1/head"
	assert.Equal(t, "branch", GenerateGiteaContext(t.Context(), run, nil, nil)["ref_type"])

	payload.PullRequest.Index, payload.PullRequest.MergedCommitID = 1, new("merge-sha")
	payloadBytes, err = json.Marshal(payload)
	require.NoError(t, err)
	run.EventPayload = string(payloadBytes)
	giteaCtx = GenerateGiteaContext(t.Context(), run, nil, nil)
	assert.Equal(t, "refs/pull/1/merge", giteaCtx["ref"])
	assert.Equal(t, "merge-sha", giteaCtx["sha"])

	payload.PullRequest.HasMerged = true
	payloadBytes, err = json.Marshal(payload)
	require.NoError(t, err)
	run.EventPayload = string(payloadBytes)
	assert.Equal(t, "head-sha", GenerateGiteaContext(t.Context(), run, nil, nil)["sha"])

	defer test.MockVariableValue(&setting.Actions.ArtifactRetentionDays, 7)()
	assert.Equal(t, "7", GenerateGiteaContext(t.Context(), run, nil, nil)["retention_days"])
	setting.Actions.ArtifactRetentionDays = 0
	assert.Empty(t, GenerateGiteaContext(t.Context(), run, nil, nil)["retention_days"])
}

func TestGenerateGiteaContextStackedPullRequestTarget(t *testing.T) {
	payload := api.PullRequestPayload{
		PullRequest: &api.PullRequest{
			Base:  &api.PRBranchInfo{Ref: "feature-parent", Sha: "parent-sha"},
			Head:  &api.PRBranchInfo{Ref: "feature-layer", Sha: "head-sha"},
			Stack: &api.PullRequestStackRef{Number: 7, Size: 3, Position: 2, Base: &api.PullRequestStackBase{Ref: "release", Sha: "trunk-sha"}},
		},
	}
	payloadBytes, err := json.Marshal(payload)
	require.NoError(t, err)
	run := &actions_model.ActionRun{
		Event:        webhook_module.HookEventPullRequest,
		TriggerEvent: string(actions_module.GithubEventPullRequestTarget),
		EventPayload: string(payloadBytes),
		TriggerUser:  &user_model.User{Name: "test-user"},
		Repo:         &repo_model.Repository{Name: "test-repo", OwnerName: "test-owner"},
	}

	giteaCtx := GenerateGiteaContext(t.Context(), run, nil, nil)
	assert.Equal(t, "release", giteaCtx["base_ref"])
	assert.Equal(t, "refs/heads/release", giteaCtx["ref"])
	assert.Equal(t, "trunk-sha", giteaCtx["sha"])

	run.WorkflowRef, run.WorkflowCommitSHA = "refs/heads/main", "default-sha"
	giteaCtx = GenerateGiteaContext(t.Context(), run, nil, nil)
	assert.Equal(t, "release", giteaCtx["base_ref"])
	assert.Equal(t, "refs/heads/main", giteaCtx["ref"])
	assert.Equal(t, "default-sha", giteaCtx["sha"])
	event, ok := giteaCtx["event"].(map[string]any)
	require.True(t, ok)
	pullRequest, ok := event["pull_request"].(map[string]any)
	require.True(t, ok)
	base, ok := pullRequest["base"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "feature-parent", base["ref"])
}

func TestGenerateGiteaContextRefProtected(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 4})
	require.NoError(t, git_model.UpdateProtectBranch(t.Context(), repo, &git_model.ProtectedBranch{
		RepoID:   repo.ID,
		RuleName: "master",
	}, git_model.WhitelistOptions{}))
	require.NoError(t, git_model.InsertProtectedTag(t.Context(), &git_model.ProtectedTag{
		RepoID:      repo.ID,
		NamePattern: "v*",
	}))

	for _, tc := range []struct {
		ref       string
		protected bool
	}{
		{"refs/heads/master", true},
		{"refs/tags/v1.0.0", true},
		{"refs/tags/other", false},
	} {
		gitCtx := GenerateGiteaContext(t.Context(), &actions_model.ActionRun{
			RepoID:      repo.ID,
			Repo:        repo,
			TriggerUser: &user_model.User{Name: "test-user"},
			Ref:         tc.ref,
		}, nil, nil)
		assert.Equal(t, tc.protected, gitCtx["ref_protected"])
	}
}

// TestGenerateGiteaContext_NilAttempt verifies that, with no explicit attempt,
// use GetLatestAttempt to load the latest attempt and resolve attempt-related context variables.
func TestGenerateGiteaContext_NilAttempt(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 4})
	require.NoError(t, repo.LoadOwner(t.Context()))
	actor := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})     // initiated the run
	triggerer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}) // initiated the latest attempt

	run := &actions_model.ActionRun{
		RepoID: repo.ID, Repo: repo, OwnerID: repo.OwnerID,
		TriggerUserID: actor.ID, TriggerUser: actor,
		WorkflowID: "test.yml", Index: 99600, Ref: "refs/heads/main",
		CommitSHA: "c2d72f548424103f01ee1dc02889c1e2bff816b0", TriggerEvent: "push",
		Status: actions_model.StatusRunning,
	}
	require.NoError(t, db.Insert(t.Context(), run))
	attempt := &actions_model.ActionRunAttempt{
		RepoID: repo.ID, RunID: run.ID, Attempt: 3, TriggerUserID: triggerer.ID, Status: actions_model.StatusRunning,
	}
	require.NoError(t, db.Insert(t.Context(), attempt))
	run.LatestAttemptID = attempt.ID
	job := &actions_model.ActionRunJob{
		RunID: run.ID, RunAttemptID: attempt.ID, AttemptJobID: 1, RepoID: repo.ID, OwnerID: repo.OwnerID,
		Name: "j", JobID: "j", Attempt: attempt.Attempt, Status: actions_model.StatusRunning,
	}
	require.NoError(t, db.Insert(t.Context(), job))

	// attempt == nil forces the fallback lookup via run.GetLatestAttempt.
	gitCtx := GenerateGiteaContext(t.Context(), run, nil, job)
	assert.Equal(t, actor.Name, gitCtx["actor"])
	assert.Equal(t, triggerer.Name, gitCtx["triggering_actor"])
	assert.Equal(t, "3", gitCtx["run_attempt"])
}
