// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func insertCleanupRun(t *testing.T, index int64, status actions_model.Status, created timeutil.TimeStamp) *actions_model.ActionRun {
	t.Helper()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	run := &actions_model.ActionRun{
		Title: "cleanup-run", RepoID: repo.ID, OwnerID: repo.OwnerID, WorkflowID: "test.yaml", Index: index,
		TriggerUserID: 1, Ref: "refs/heads/main",
		CommitSHA: "c2d72f548424103f01ee1dc02889c1e2bff816b0", Event: "pull_request", TriggerEvent: "pull_request",
		Status: status,
	}
	require.NoError(t, db.Insert(t.Context(), run))
	// XORM's "created" tag ignores explicit updates to the column even with NoAutoTime, so backdate it with raw SQL.
	_, err := db.GetEngine(t.Context()).Exec("UPDATE action_run SET created = ? WHERE id = ?", created, run.ID)
	require.NoError(t, err)
	return run
}

func deleteAllRuns(t *testing.T) {
	t.Helper()
	_, err := db.GetEngine(t.Context()).Exec("DELETE FROM action_run")
	require.NoError(t, err)
}

func TestCleanupOldRuns(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Actions.RunRetentionDays, 30)()

	now := timeutil.TimeStampNow()
	old := now.AddDuration(-40 * 24 * time.Hour)
	deleteAllRuns(t)

	t.Run("disabled retention is a no-op", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Actions.RunRetentionDays, 0)()
		run := insertCleanupRun(t, 2001, actions_model.StatusSuccess, old)
		require.NoError(t, CleanupOldRuns(t.Context()))
		unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRun{ID: run.ID})
	})

	t.Run("deletes old done runs, keeps recent and in-progress runs", func(t *testing.T) {
		defer test.MockVariableValue(&cleanupOldRunsBatchSize, 3)() // also test the batch
		oldSuccess := insertCleanupRun(t, 2002, actions_model.StatusSuccess, old)
		oldFailure := insertCleanupRun(t, 2003, actions_model.StatusFailure, old)
		recent := insertCleanupRun(t, 2004, actions_model.StatusSuccess, now.AddDuration(-24*time.Hour))
		oldRunning := insertCleanupRun(t, 2005, actions_model.StatusRunning, old)
		oldCanceled := insertCleanupRun(t, 2006, actions_model.StatusCancelled, old)
		oldSkipped := insertCleanupRun(t, 2007, actions_model.StatusSkipped, old)
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		runRef := git.RunRefNameFromRunID(oldSuccess.ID).String()
		require.NoError(t, git.UpdateRef(t.Context(), repo, runRef, "refs/heads/master"))

		require.NoError(t, CleanupOldRuns(t.Context()))
		assert.False(t, git.IsReferenceExist(t.Context(), repo, runRef))

		unittest.AssertNotExistsBean(t, &actions_model.ActionRun{ID: oldSuccess.ID})
		unittest.AssertNotExistsBean(t, &actions_model.ActionRun{ID: oldFailure.ID})
		unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRun{ID: recent.ID})
		unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRun{ID: oldRunning.ID})
		unittest.AssertNotExistsBean(t, &actions_model.ActionRun{ID: oldCanceled.ID})
		unittest.AssertNotExistsBean(t, &actions_model.ActionRun{ID: oldSkipped.ID})
	})
	t.Run("error during deleting", func(t *testing.T) {
		defer test.MockVariableValue(&cleanupOldRunsBatchSize, 3)()
		defer test.MockVariableValue(&setting.IsInTesting, false)() // skip the panic
		deleteAllRuns(t)

		for i := range int64(6) {
			insertCleanupRun(t, 3000+i, actions_model.StatusSuccess, old)
		}
		var deletedIndices []int64
		deleteRun := func(ctx context.Context, run *actions_model.ActionRun) error {
			if run.Index%2 == 0 {
				return errors.New("some error")
			}
			deletedIndices = append(deletedIndices, run.Index)
			_, err := db.DeleteByID[actions_model.ActionRun](ctx, run.ID)
			return err
		}
		total, err := cleanupOldRuns(t.Context(), now, []actions_model.Status{actions_model.StatusSuccess}, deleteRun)
		require.NoError(t, err)
		// 3000/3002/3004 keep failing and fill up the batch, so the loop stops after 3001 and 3003
		assert.Equal(t, 2, total)
		assert.Equal(t, []int64{3001, 3003}, deletedIndices)
	})
}

func TestCleanupRetentionZeroKeepsForever(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Actions.LogRetentionDays, 0)()
	defer test.MockVariableValue(&setting.Actions.ArtifactRetentionDays, 0)()

	liveLogs := unittest.Cond("stopped > 0 AND log_expired = ?", false)

	t.Run("logs", func(t *testing.T) {
		before := unittest.GetCount(t, &actions_model.ActionTask{}, liveLogs)
		require.Positive(t, before)
		require.NoError(t, CleanupExpiredLogs(t.Context()))
		assert.Equal(t, before, unittest.GetCount(t, &actions_model.ActionTask{}, liveLogs))
	})

	t.Run("artifacts", func(t *testing.T) {
		task := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionTask{ID: 47})
		art, err := actions_model.CreateArtifact(t.Context(), task, "never-expires", "a.txt", optional.None[timeutil.TimeStamp]())
		require.NoError(t, err)
		assert.Zero(t, art.ExpiredUnix)

		// a workflow-requested expiry is bounded, only the instance default may mean never
		asked, err := actions_model.CreateArtifact(t.Context(), task, "client-asked", "b.txt", optional.Some(timeutil.TimeStampNow()))
		require.NoError(t, err)
		assert.Positive(t, asked.ExpiredUnix)

		// re-uploading refreshes the expiry and returns it
		reuploaded, err := actions_model.CreateArtifact(t.Context(), task, "client-asked", "b.txt", optional.None[timeutil.TimeStamp]())
		require.NoError(t, err)
		assert.Zero(t, reuploaded.ExpiredUnix)

		// a past expiry must stay reapable, not land on the sentinel
		past, err := actions_model.CreateArtifact(t.Context(), task, "long-gone", "c.txt", optional.Some(timeutil.TimeStamp(-1000)))
		require.NoError(t, err)
		assert.Positive(t, past.ExpiredUnix)

		_, err = db.GetEngine(t.Context()).In("id", art.ID, past.ID).Cols("status").
			Update(&actions_model.ActionArtifact{Status: actions_model.ArtifactStatusUploadConfirmed})
		require.NoError(t, err)
		require.NoError(t, actions_model.UpdateArtifact(t.Context(), &actions_model.ActionArtifact{ID: past.ID, ExpiredUnix: 1}, "expired_unix"))
		expiring, err := actions_model.ListNeedExpiredArtifacts(t.Context(), 0, timeutil.TimeStampNow(), 100)
		require.NoError(t, err)
		ids := container.FilterSlice(expiring, func(a *actions_model.ActionArtifact) (int64, bool) { return a.ID, true })
		assert.NotContains(t, ids, art.ID)
		assert.Contains(t, ids, past.ID)
	})
}

type recordingArtifactCleanupStorage struct {
	storage.ObjectStorage
	deleted []string
}

func (s *recordingArtifactCleanupStorage) Delete(path string) error {
	s.deleted = append(s.deleted, path)
	return nil
}

func TestArtifactCleanupBatches(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	_, err := db.GetEngine(t.Context()).Exec("DELETE FROM action_artifact")
	require.NoError(t, err)
	cutoff := timeutil.TimeStampNow()
	const count = 205
	rows := make([]*actions_model.ActionArtifact, 0, count)
	for i := range count {
		rows = append(rows, &actions_model.ActionArtifact{RunID: 1234567, ArtifactName: fmt.Sprintf("batch-%d", i), ArtifactPath: "artifact", StoragePath: fmt.Sprintf("stored-%d", i), Status: actions_model.ArtifactStatusUploadConfirmed, ExpiredUnix: cutoff - 1})
	}
	for i := 0; i < len(rows); i += 50 {
		_, err = db.GetEngine(t.Context()).Insert(rows[i:min(i+50, len(rows))])
		require.NoError(t, err)
	}
	first, err := actions_model.ListNeedExpiredArtifacts(t.Context(), 0, cutoff, 100)
	require.NoError(t, err)
	require.Len(t, first, 100)
	second, err := actions_model.ListNeedExpiredArtifacts(t.Context(), first[99].ID, cutoff, 100)
	require.NoError(t, err)
	require.Len(t, second, 100)
	require.Greater(t, second[0].ID, first[99].ID)
	// A renewed artifact must not be marked or deleted using an earlier selection.
	renewed := first[0]
	require.NoError(t, actions_model.UpdateArtifact(t.Context(), &actions_model.ActionArtifact{ID: renewed.ID, ExpiredUnix: cutoff + 3600}, "expired_unix"))
	changed, err := actions_model.ClaimArtifactExpiry(t.Context(), first[0], cutoff)
	require.NoError(t, err)
	require.False(t, changed)
	// Simulate a whole batch of failing rows; the next batch must still be handled.
	st := &recordingArtifactCleanupStorage{ObjectStorage: storage.ActionsArtifacts}
	defer test.MockVariableValue(&storage.ActionsArtifacts, storage.ObjectStorage(st))()
	failBefore := first[99].ID
	require.NoError(t, processArtifactCleanupBatches(t.Context(), func(ctx context.Context, afterID int64) ([]*actions_model.ActionArtifact, error) {
		return actions_model.ListNeedExpiredArtifacts(ctx, afterID, cutoff, deleteArtifactBatchSize)
	}, func(ctx context.Context, art *actions_model.ActionArtifact) (bool, error) {
		if art.ID <= failBefore {
			return false, errors.New("injected mark failure")
		}
		return actions_model.ClaimArtifactExpiry(ctx, art, cutoff)
	}, actions_model.SetArtifactExpired))
	require.Len(t, st.deleted, 105)
	require.NotContains(t, st.deleted, renewed.StoragePath)
	remaining, err := actions_model.ListNeedExpiredArtifacts(t.Context(), 0, cutoff, 100)
	require.NoError(t, err)
	require.Len(t, remaining, 99)
	st.deleted = nil
	require.NoError(t, cleanExpiredArtifacts(t.Context()))
	require.Len(t, st.deleted, 99)
	require.NotContains(t, st.deleted, renewed.StoragePath)
}

type retryArtifactStorage struct {
	storage.ObjectStorage
	fail string
}

func (s *retryArtifactStorage) Delete(path string) error {
	if path == s.fail {
		return errors.New("injected storage failure")
	}
	return s.ObjectStorage.Delete(path)
}

func TestArtifactCleanupRetriesFailedDeletion(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	_, err := db.GetEngine(ctx).Exec("DELETE FROM action_artifact")
	require.NoError(t, err)
	st, err := storage.NewStorage(setting.LocalStorageType, &setting.Storage{Path: t.TempDir()})
	require.NoError(t, err)
	wrapped := &retryArtifactStorage{ObjectStorage: st}
	defer test.MockVariableValue(&storage.ActionsArtifacts, storage.ObjectStorage(wrapped))()
	for _, initial := range []actions_model.ArtifactStatus{actions_model.ArtifactStatusUploadConfirmed, actions_model.ArtifactStatusPendingDeletion} {
		t.Run(initial.ToString(), func(t *testing.T) {
			name := fmt.Sprintf("artifact-%d", initial)
			wrapped.fail = name
			_, err := st.Save(name, strings.NewReader("data"), 4)
			require.NoError(t, err)
			art := &actions_model.ActionArtifact{RunID: 1234567, ArtifactName: name, ArtifactPath: name, StoragePath: name, Status: initial, ExpiredUnix: timeutil.TimeStampNow() - 1000}
			require.NoError(t, db.Insert(ctx, art))
			require.NoError(t, CleanupArtifacts(ctx))
			current := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: art.ID})
			want := actions_model.ArtifactStatusExpiryPending
			if initial == actions_model.ArtifactStatusPendingDeletion {
				want = initial
			}
			require.Equal(t, want, current.Status)
			_, err = st.Stat(name)
			require.NoError(t, err)
			if initial == actions_model.ArtifactStatusUploadConfirmed {
				require.True(t, current.Status.IsExpired())
				require.Equal(t, "expired", current.Status.ToString())
			}
			wrapped.fail = ""
			require.NoError(t, CleanupArtifacts(ctx))
			current = unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: art.ID})
			want = actions_model.ArtifactStatusExpired
			if initial == actions_model.ArtifactStatusPendingDeletion {
				want = actions_model.ArtifactStatusDeleted
			}
			require.Equal(t, want, current.Status)
			_, err = st.Stat(name)
			require.ErrorIs(t, err, os.ErrNotExist)
		})
	}
	// Missing object means an earlier removal succeeded even if the DB update was lost.
	art := &actions_model.ActionArtifact{RunID: 1234567, ArtifactName: "missing", ArtifactPath: "missing", StoragePath: "missing", Status: actions_model.ArtifactStatusExpiryPending}
	require.NoError(t, db.Insert(ctx, art))
	require.NoError(t, CleanupArtifacts(ctx))
	current := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionArtifact{ID: art.ID})
	require.Equal(t, actions_model.ArtifactStatusExpired, current.Status)
}
