// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"sync"
	"testing"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFinalizeRun(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	run := &actions_model.ActionRun{ID: 99871, Index: 99871, RepoID: 4, OwnerID: 1, Status: actions_model.StatusSuccess}
	require.NoError(t, db.Insert(ctx, run))
	attempt := &actions_model.ActionRunAttempt{RepoID: run.RepoID, RunID: run.ID, Attempt: 1, Status: actions_model.StatusSuccess}
	require.NoError(t, db.Insert(ctx, attempt))
	run.LatestAttemptID = attempt.ID
	require.NoError(t, actions_model.UpdateRun(ctx, run, "latest_attempt_id"))

	stale := *run
	assert.ErrorIs(t, FinalizeRun(ctx, run, attempt.ID+1), util.ErrAlreadyExist)
	attempt.Status = actions_model.StatusRunning
	require.NoError(t, actions_model.UpdateRunAttempt(ctx, attempt, "status"))
	run, err := actions_model.GetRunByRepoAndID(ctx, run.RepoID, run.ID)
	require.NoError(t, err)
	assert.Error(t, FinalizeRun(ctx, run, attempt.ID))
	attempt.Status = actions_model.StatusSuccess
	require.NoError(t, actions_model.UpdateRunAttempt(ctx, attempt, "status"))
	run, err = actions_model.GetRunByRepoAndID(ctx, run.RepoID, run.ID)
	require.NoError(t, err)
	require.NoError(t, FinalizeRun(ctx, run, attempt.ID))
	stored, err := actions_model.GetRunByRepoAndID(ctx, run.RepoID, run.ID)
	require.NoError(t, err)
	assert.True(t, stored.IsFinalized)
	assert.Equal(t, attempt.ID, stored.LatestAttemptID)
	assert.ErrorIs(t, FinalizeRun(ctx, &stale, attempt.ID), util.ErrAlreadyExist)
	assert.ErrorIs(t, validateRerun(ctx, stored, nil, nil, nil), util.ErrInvalidArgument)
	assert.ErrorContains(t, validateRerun(ctx, stored, nil, nil, nil), "finalized")
	_, err = actions_model.GetRunAttemptByRepoAndID(ctx, run.RepoID, attempt.ID)
	assert.NoError(t, err)
}

func TestFinalizeRejectsPreparedRerun(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	run := insertMaxParallelRun(t, maxParallelWorkflow, false)
	attempt, has, err := run.GetLatestAttempt(ctx)
	require.NoError(t, err)
	require.True(t, has)
	attempt.Status = actions_model.StatusSuccess
	require.NoError(t, actions_model.UpdateRunAttempt(ctx, attempt, "status"))
	run, err = actions_model.GetRunByRepoAndID(ctx, run.RepoID, run.ID)
	require.NoError(t, err)
	plan, err := buildRerunPlan(ctx, run, &user_model.User{ID: 1}, nil)
	require.NoError(t, err)
	observed := *run
	require.NoError(t, FinalizeRun(ctx, &observed, attempt.ID))
	_, err = execRerunPlan(ctx, plan)
	require.ErrorIs(t, err, util.ErrAlreadyExist)
	stored, err := actions_model.GetRunByRepoAndID(ctx, run.RepoID, run.ID)
	require.NoError(t, err)
	assert.True(t, stored.IsFinalized)
	assert.Equal(t, attempt.ID, stored.LatestAttemptID)
}

func TestFinalizeAfterLegacyAttemptBackfill(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	run := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRun{ID: 795})
	require.Zero(t, run.LatestAttemptID)
	require.True(t, run.Status.IsDone())
	stale := *run
	require.NoError(t, createOriginalAttemptForLegacyRun(ctx, run))
	assert.ErrorIs(t, FinalizeRun(ctx, &stale, 0), util.ErrAlreadyExist)
	current, err := actions_model.GetRunByRepoAndID(ctx, run.RepoID, run.ID)
	require.NoError(t, err)
	require.NotZero(t, current.LatestAttemptID)
	require.NoError(t, FinalizeRun(ctx, current, current.LatestAttemptID))
}

func TestFinalizeRunAndRerunAdmissionSerialize(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	run := &actions_model.ActionRun{ID: 99872, Index: 99872, RepoID: 4, OwnerID: 1, Status: actions_model.StatusSuccess}
	require.NoError(t, db.Insert(ctx, run))
	attempt := &actions_model.ActionRunAttempt{RepoID: run.RepoID, RunID: run.ID, Attempt: 1, Status: actions_model.StatusSuccess}
	require.NoError(t, db.Insert(ctx, attempt))
	run.LatestAttemptID = attempt.ID
	require.NoError(t, actions_model.UpdateRun(ctx, run, "latest_attempt_id"))
	finalizer, rerunner := *run, *run
	start := make(chan struct{})
	var wg sync.WaitGroup
	var finalErr, retryErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		finalErr = FinalizeRun(ctx, &finalizer, attempt.ID)
	}()
	go func() {
		defer wg.Done()
		<-start
		retryErr = db.WithTx(ctx, func(txCtx context.Context) error {
			if err := actions_model.ClaimCompletedRun(txCtx, &rerunner); err != nil {
				return err
			}
			next := &actions_model.ActionRunAttempt{RepoID: run.RepoID, RunID: run.ID, Attempt: 2, Status: actions_model.StatusWaiting}
			if err := db.Insert(txCtx, next); err != nil {
				return err
			}
			rerunner.LatestAttemptID = next.ID
			return actions_model.UpdateRun(txCtx, &rerunner, "latest_attempt_id")
		})
	}()
	close(start)
	wg.Wait()
	require.NotEqual(t, finalErr == nil, retryErr == nil, "exactly one transition must succeed: finalize=%v rerun=%v", finalErr, retryErr)
	stored, err := actions_model.GetRunByRepoAndID(ctx, run.RepoID, run.ID)
	require.NoError(t, err)
	assert.Equal(t, finalErr == nil, stored.IsFinalized)
	if retryErr == nil {
		assert.NotEqual(t, attempt.ID, stored.LatestAttemptID)
	}
}
