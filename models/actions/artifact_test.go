// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"errors"
	"testing"
	"time"

	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKeepLatestAttemptArtifacts(t *testing.T) {
	arts := []*ActionArtifact{
		{ID: 1, RunAttemptID: 1, ArtifactName: "inherited"},
		{ID: 2, RunAttemptID: 1, ArtifactName: "shadowed", ArtifactPath: "a.txt"},
		{ID: 3, RunAttemptID: 1, ArtifactName: "shadowed", ArtifactPath: "b.txt"},
		{ID: 4, RunAttemptID: 2, ArtifactName: "shadowed", ArtifactPath: "c.txt"},
		{ID: 5, RunAttemptID: 2, ArtifactName: "own"},
	}

	// the whole "shadowed" group of attempt 1 is dropped, its multi-file rows must not mix with attempt 2
	var ids []int64
	for _, art := range keepLatestAttemptArtifacts(arts) {
		ids = append(ids, art.ID)
	}
	assert.Equal(t, []int64{1, 4, 5}, ids)
}

func TestArtifactExpiry(t *testing.T) {
	defer timeutil.MockSet(time.Unix(1_000_000_000, 0))()
	now := timeutil.TimeStampNow()
	days := func(n int64) timeutil.TimeStamp { return now.Add(n * timeutil.Day) }
	requested := optional.Some[timeutil.TimeStamp]

	defer test.MockVariableValue(&setting.Actions.ArtifactRetentionDays, 90)()
	assert.Equal(t, days(90), artifactExpiry(optional.None[timeutil.TimeStamp]()))
	assert.Equal(t, days(5), artifactExpiry(requested(days(5))))
	assert.Equal(t, days(1), artifactExpiry(requested(days(-2))), "runner clock behind must not expire the artifact at once")
	assert.Equal(t, days(90), artifactExpiry(requested(days(1000))), "runner must not exceed the instance retention")

	setting.Actions.ArtifactRetentionDays = 0
	assert.Equal(t, artifactKeepForever, artifactExpiry(optional.None[timeutil.TimeStamp]()))
	assert.Equal(t, days(1000), artifactExpiry(requested(days(1000))))
	assert.Equal(t, days(1), artifactExpiry(requested(now)))
}

func TestPublishArtifactRejectsStaleWriter(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	art := &ActionArtifact{RunID: 1234567, ArtifactName: "publication", ArtifactPath: "test", Status: ArtifactStatusUploadPending, StoragePath: "old"}
	_, err := db.GetEngine(t.Context()).Insert(art)
	require.NoError(t, err)
	winner, loser := *art, *art
	winner.StoragePath = "winner"
	winner.Status = ArtifactStatusUploadConfirmed
	loser.StoragePath = "loser"
	loser.Status = ArtifactStatusUploadConfirmed
	require.NoError(t, PublishArtifact(t.Context(), &winner, art.Status, art.StoragePath, "storage_path", "status"))
	require.ErrorIs(t, PublishArtifact(t.Context(), &loser, art.Status, art.StoragePath, "storage_path", "status"), ErrArtifactPublicationConflict)
	actual, exists, err := db.GetByID[ActionArtifact](t.Context(), art.ID)
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, "winner", actual.StoragePath)
	require.NoError(t, SetArtifactNeedDeleteByID(t.Context(), art.ID))
	require.ErrorIs(t, PublishArtifact(t.Context(), &loser, ArtifactStatusUploadConfirmed, "winner", "storage_path", "status"), ErrArtifactPublicationConflict)
}

func TestPublishArtifactConcurrentWriters(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	for i := range 10 {
		art := &ActionArtifact{RunID: int64(9876500 + i), ArtifactName: "concurrent", ArtifactPath: "test", Status: ArtifactStatusUploadPending, StoragePath: "upload"}
		_, err := db.GetEngine(t.Context()).Insert(art)
		require.NoError(t, err)
		type result struct {
			path string
			err  error
		}
		results := make(chan result, 2)
		start := make(chan struct{})
		for _, path := range []string{"candidate-a", "candidate-b"} {
			go func() {
				candidate := *art
				candidate.StoragePath = path
				candidate.Status = ArtifactStatusUploadConfirmed
				<-start
				err := PublishArtifact(t.Context(), &candidate, art.Status, art.StoragePath, "storage_path", "status")
				results <- result{path, err}
			}()
		}
		close(start)
		first, second := <-results, <-results
		if first.err != nil {
			first, second = second, first
		}
		require.NoError(t, first.err)
		require.Error(t, second.err)
		actual, exists, err := db.GetByID[ActionArtifact](t.Context(), art.ID)
		require.NoError(t, err)
		require.True(t, exists)
		require.Equal(t, first.path, actual.StoragePath)
		require.Equal(t, ArtifactStatusUploadConfirmed, actual.Status)
	}
}

func TestReconcileArtifactPublication(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	lostResponse := errors.New("injected database response lost")
	for _, scenario := range []string{"committed", "cancelled after commit", "not committed", "different winner", "different size", "pending same path", "explicit conflict", "normal success"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			original := &ActionArtifact{RunID: 7654321, ArtifactName: scenario, ArtifactPath: "test", Status: ArtifactStatusUploadPending, StoragePath: "old", FileSize: 1000, FileCompressedSize: 1000}
			require.NoError(t, db.Insert(ctx, original))
			candidate := *original
			candidate.StoragePath = "candidate"
			candidate.Status = ArtifactStatusUploadConfirmed
			candidate.FileCompressedSize = 100
			candidate.StorageEncoding = StorageEncodingZstdSeekable
			if scenario == "pending same path" {
				candidate.StoragePath = original.StoragePath
			}
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			err := reconcileArtifactPublication(&candidate, func() error {
				switch scenario {
				case "explicit conflict":
					return ErrArtifactPublicationConflict
				case "not committed", "pending same path":
					return lostResponse
				}
				winner := candidate
				if scenario == "different winner" {
					winner.StoragePath = "another"
				}
				if scenario == "different size" {
					winner.FileCompressedSize++
				}
				require.NoError(t, PublishArtifact(ctx, &winner, original.Status, original.StoragePath, "storage_path", "status", "file_size", "file_compressed_size", "storage_encoding"))
				if scenario == "normal success" {
					return nil
				}
				if scenario == "cancelled after commit" {
					cancel()
				}
				return lostResponse
			})
			switch scenario {
			case "committed", "cancelled after commit", "normal success":
				require.NoError(t, err)
			case "explicit conflict":
				require.ErrorIs(t, err, ErrArtifactPublicationConflict)
			default:
				require.ErrorIs(t, err, lostResponse)
			}
		})
	}
}

func TestPublishArtifactRejectsStaleAppendOffset(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	observed := &ActionArtifact{RunID: 9876543, ArtifactName: "offset-fence", ArtifactPath: "archive.zip", Status: ArtifactStatusUploadPending, StoragePath: "generation", FileSize: 10, FileCompressedSize: 10}
	require.NoError(t, db.Insert(ctx, observed))
	winner, loser, final := *observed, *observed, *observed
	winner.FileSize = 20
	winner.FileCompressedSize = 20
	loser.FileSize = 30
	loser.FileCompressedSize = 30
	final.Status = ArtifactStatusUploadConfirmed
	final.StoragePath = "final"
	require.NoError(t, PublishArtifactIfUnchanged(ctx, &winner, observed, "file_size", "file_compressed_size"))
	require.ErrorIs(t, PublishArtifactIfUnchanged(ctx, &loser, observed, "file_size", "file_compressed_size"), ErrArtifactPublicationConflict)
	require.ErrorIs(t, PublishFinalizedArtifactIfUnchanged(ctx, &final, observed, "storage_path", "status", "file_size", "file_compressed_size"), ErrArtifactPublicationConflict)
	actual, exists, err := db.GetByID[ActionArtifact](ctx, observed.ID)
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, winner.FileSize, actual.FileSize)
	require.Equal(t, winner.StoragePath, actual.StoragePath)
	final = *actual
	final.StoragePath = "final"
	final.Status = ArtifactStatusUploadConfirmed
	require.NoError(t, PublishFinalizedArtifactIfUnchanged(ctx, &final, actual, "storage_path", "status"))
}
