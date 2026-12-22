// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"uuid"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/globallock"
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
		expiring, err := actions_model.ListNeedExpiredArtifacts(t.Context())
		require.NoError(t, err)
		ids := container.FilterSlice(expiring, func(a *actions_model.ActionArtifact) (int64, bool) { return a.ID, true })
		assert.NotContains(t, ids, art.ID)
		assert.Contains(t, ids, past.ID)
	})
}

func TestCleanupObsoleteArtifactUploadGenerations(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	dir := t.TempDir()
	st, err := storage.NewStorage(setting.LocalStorageType, &setting.Storage{Path: dir})
	require.NoError(t, err)
	art := &actions_model.ActionArtifact{RunID: 1234567, ArtifactName: "generation-cleanup", ArtifactPath: "test", Status: actions_model.ArtifactStatusUploadPending}
	require.NoError(t, db.Insert(t.Context(), art))
	prefix := fmt.Sprintf("%s%d/%d/", actions_model.ArtifactUploadGenerationPrefix, art.RunID, art.ID)
	active := prefix + "11111111-1111-1111-1111-111111111111"
	obsolete := prefix + "22222222-2222-2222-2222-222222222222"
	art.StoragePath = active
	require.NoError(t, actions_model.UpdateArtifact(t.Context(), art, "storage_path"))
	old := time.Now().Add(-3 * time.Hour)
	cutoff := time.Now().Add(-2 * time.Hour)
	activeChunk := active + "/active.chunk"
	obsoleteChunk := obsolete + "/obsolete.chunk"
	fresh := obsolete + "/fresh.chunk"
	other := "tmp-upload/unrelated.chunk"
	for _, p := range []string{activeChunk, obsoleteChunk, fresh, other} {
		_, err = st.Save(p, strings.NewReader("chunk"), 5)
		require.NoError(t, err)
		if p != fresh {
			require.NoError(t, os.Chtimes(filepath.Join(dir, p), old, old))
		}
	}
	require.NoError(t, cleanObsoleteArtifactUploadGenerations(t.Context(), st, cutoff))
	_, err = st.Stat(obsoleteChunk)
	require.ErrorIs(t, err, os.ErrNotExist)
	for _, p := range []string{activeChunk, fresh, other} {
		_, err = st.Stat(p)
		require.NoError(t, err)
	}
	// A process interruption after publication leaves unreferenced upload chunks.
	art.StoragePath = "published"
	art.Status = actions_model.ArtifactStatusUploadConfirmed
	require.NoError(t, actions_model.UpdateArtifact(t.Context(), art, "storage_path", "status"))
	require.NoError(t, cleanObsoleteArtifactUploadGenerations(t.Context(), st, cutoff))
	_, err = st.Stat(activeChunk)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestCleanupArtifactPublicationMarkers(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	dir := t.TempDir()
	st, err := storage.NewStorage(setting.LocalStorageType, &setting.Storage{Path: dir})
	require.NoError(t, err)
	art := &actions_model.ActionArtifact{RunID: 1234567, ArtifactName: "publication-cleanup", ArtifactPath: "archive.zip", Status: actions_model.ArtifactStatusUploadPending}
	require.NoError(t, db.Insert(t.Context(), art))
	generation := fmt.Sprintf("%d/%d/11111111-1111-1111-1111-111111111111", art.RunID, art.ID)
	art.StoragePath = actions_model.ArtifactUploadGenerationPrefix + generation
	require.NoError(t, actions_model.UpdateArtifact(t.Context(), art, "storage_path"))
	old := time.Now().Add(-3 * time.Hour)
	cutoff := time.Now().Add(-2 * time.Hour)
	save := func(p string, aged bool) {
		t.Helper()
		_, err := st.Save(p, strings.NewReader("x"), 1)
		require.NoError(t, err)
		if aged {
			require.NoError(t, os.Chtimes(filepath.Join(dir, p), old, old))
		}
	}
	paths := func(attempt string) (string, string, string) {
		tail := generation + "/" + attempt
		return actions_model.ArtifactPublicationMarkerPrefix + tail, actions_model.ArtifactPublicationObjectPrefix + tail + "/artifact.chunk", actions_model.ArtifactPublicationObjectPrefix + tail + "/artifact.chunk.aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa.zst"
	}
	winnerMarker, winnerRaw, winner := paths("22222222-2222-2222-2222-222222222222")
	loserMarker, loserRaw, loser := paths("33333333-3333-3333-3333-333333333333")
	freshMarker, freshRaw, _ := paths("44444444-4444-4444-4444-444444444444")
	emptyMarker, _, _ := paths("55555555-5555-5555-5555-555555555555")
	for _, p := range []string{winnerMarker, winnerRaw, winner, loserMarker, loserRaw, loser, emptyMarker} {
		save(p, true)
	}
	save(freshMarker, false)
	save(freshRaw, false)
	present := func(p string) { t.Helper(); _, err := st.Stat(p); require.NoError(t, err) }
	absent := func(p string) { t.Helper(); _, err := st.Stat(p); require.ErrorIs(t, err, os.ErrNotExist) }
	require.NoError(t, cleanArtifactPublicationMarkers(t.Context(), st, cutoff))
	for _, p := range []string{winnerMarker, winnerRaw, winner, loserMarker, loserRaw, loser, emptyMarker} {
		present(p)
	}
	// A winning candidate has committed; only its exact storage pointer is protected.
	art.StoragePath = winner
	art.Status = actions_model.ArtifactStatusUploadConfirmed
	require.NoError(t, actions_model.UpdateArtifact(t.Context(), art, "storage_path", "status"))
	release, err := globallock.Lock(t.Context(), actions_model.ArtifactAppendLockKey(art.ID))
	require.NoError(t, err)
	err = cleanArtifactPublicationMarkers(t.Context(), st, cutoff)
	release()
	require.NoError(t, err)
	present(loserMarker)
	present(loser)
	require.NoError(t, cleanArtifactPublicationMarkers(t.Context(), st, cutoff))
	present(winner)
	present(freshMarker)
	present(freshRaw)
	for _, p := range []string{winnerMarker, winnerRaw, loserMarker, loserRaw, loser, emptyMarker} {
		absent(p)
	}
	require.NoError(t, cleanArtifactPublicationMarkers(t.Context(), st, cutoff))
	present(winner)
}

func TestCleanupArtifactPublicationMarkersRemote(t *testing.T) {
	for _, kind := range []setting.StorageType{setting.S3StorageType, setting.AzureBlobStorageType} {
		t.Run(string(kind), func(t *testing.T) {
			var cfg setting.Storage
			base := "publication-marker-test-" + uuid.New().String()
			switch kind {
			case setting.S3StorageType:
				endpoint := os.Getenv("TEST_S3_ENDPOINT")
				if endpoint == "" {
					t.Skip("isolated S3 endpoint required")
				}
				cfg.S3Config = setting.S3StorageConfig{Endpoint: endpoint, AccessKeyID: "123456", SecretAccessKey: "12345678", Bucket: "gitea", Location: "us-east-1", BasePath: base}
			case setting.AzureBlobStorageType:
				endpoint := os.Getenv("TEST_AZURESTORAGE_ENDPOINT")
				if endpoint == "" {
					t.Skip("isolated Azure endpoint required")
				}
				cfg.AzureBlobConfig = setting.AzureBlobStorageConfig{Endpoint: endpoint, AccountName: "devstoreaccount1", AccountKey: "Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw==", Container: "test-container", BasePath: base}
			}
			st, err := storage.NewStorage(kind, &cfg)
			require.NoError(t, err)
			defer func() { require.NoError(t, storage.Clean(st)) }()
			require.NoError(t, unittest.PrepareTestDatabase())
			art := &actions_model.ActionArtifact{RunID: 1234568, ArtifactName: "remote-publication", ArtifactPath: "archive.zip", Status: actions_model.ArtifactStatusUploadPending}
			require.NoError(t, db.Insert(t.Context(), art))
			for _, direct := range []bool{false, true} {
				generation := fmt.Sprintf("%d/%d/%s", art.RunID, art.ID, uuid.New().String())
				attempt := generation + "/" + uuid.New().String()
				marker := actions_model.ArtifactPublicationMarkerPrefix + attempt
				winner := actions_model.ArtifactPublicationObjectPrefix + attempt + "/artifact.chunk"
				loser := winner + "." + uuid.New().String() + ".zst"
				art.Status = actions_model.ArtifactStatusUploadPending
				art.StoragePath = actions_model.ArtifactUploadGenerationPrefix + generation
				stage := art.StoragePath + "/chunk"
				if direct {
					art.StoragePath = actions_model.ArtifactDirectUploadPrefix + generation + "/artifact.chunk"
					stage = art.StoragePath
					marker = actions_model.ArtifactDirectPublicationMarkerPrefix + attempt
					winner = actions_model.ArtifactDirectPublicationObjectPrefix + attempt + "/artifact.chunk"
					loser = winner + "." + uuid.New().String() + ".zst"
				}
				require.NoError(t, actions_model.UpdateArtifact(t.Context(), art, "storage_path", "status"))
				for _, p := range []string{stage, marker, winner, loser} {
					_, err := st.Save(p, strings.NewReader("x"), 1)
					require.NoError(t, err)
				}
				cutoff := time.Now().Add(time.Hour)
				require.NoError(t, cleanObsoleteArtifactUploadGenerations(t.Context(), st, cutoff))
				require.NoError(t, cleanArtifactPublicationMarkers(t.Context(), st, cutoff))
				for _, p := range []string{stage, marker, winner, loser} {
					_, err := st.Stat(p)
					require.NoError(t, err)
				}
				art.Status = actions_model.ArtifactStatusUploadConfirmed
				art.StoragePath = winner
				require.NoError(t, actions_model.UpdateArtifact(t.Context(), art, "status", "storage_path"))
				require.NoError(t, cleanObsoleteArtifactUploadGenerations(t.Context(), st, cutoff))
				require.NoError(t, cleanArtifactPublicationMarkers(t.Context(), st, cutoff))
				_, err = st.Stat(winner)
				require.NoError(t, err)
				for _, p := range []string{stage, marker, loser} {
					_, err = st.Stat(p)
					require.ErrorIs(t, err, os.ErrNotExist)
				}
				require.NoError(t, cleanArtifactPublicationMarkers(t.Context(), st, cutoff))
				_, err = st.Save(stage, strings.NewReader("late"), 4)
				require.NoError(t, err)
				require.NoError(t, cleanObsoleteArtifactUploadGenerations(t.Context(), st, time.Now().Add(-time.Hour)))
				_, err = st.Stat(stage)
				require.NoError(t, err)
				require.NoError(t, cleanObsoleteArtifactUploadGenerations(t.Context(), st, cutoff))
				_, err = st.Stat(stage)
				require.ErrorIs(t, err, os.ErrNotExist)
				_, err = st.Stat(winner)
				require.NoError(t, err)
			}
		})
	}
}
