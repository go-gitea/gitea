// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/test"
	actions_service "gitea.dev/services/actions"

	"github.com/stretchr/testify/require"
)

type countedArtifactStorage struct {
	storage.ObjectStorage
	saves   []string
	opens   []string
	corrupt bool
}

func (s *countedArtifactStorage) Save(path string, r io.Reader, size int64) (int64, error) {
	s.saves = append(s.saves, path)
	if s.corrupt && strings.HasSuffix(path, ".zst") {
		return s.ObjectStorage.Save(path, bytes.NewReader(make([]byte, size)), size)
	}
	return s.ObjectStorage.Save(path, r, size)
}

func (s *countedArtifactStorage) Open(path string) (storage.Object, error) {
	s.opens = append(s.opens, path)
	return s.ObjectStorage.Open(path)
}

func TestStreamingArtifactPublication(t *testing.T) {
	defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, setting.ArtifactCompressionMaximum)()
	for _, scenario := range []string{"success", "database failure", "publication conflict", "checksum failure", "corrupt candidate", "disabled"} {
		t.Run(scenario, func(t *testing.T) {
			st, err := storage.NewStorage(setting.LocalStorageType, &setting.Storage{Path: t.TempDir()})
			require.NoError(t, err)
			data := bytes.Repeat([]byte("a useful report line\n"), 70000)
			split := len(data) / 2
			chunks := []*chunkFileItem{{Path: "chunk-1", Start: 0, End: int64(split - 1)}, {Path: "chunk-2", Start: int64(split), End: int64(len(data) - 1)}}
			_, err = st.Save("chunk-1", bytes.NewReader(data[:split]), int64(split))
			require.NoError(t, err)
			_, err = st.Save("chunk-2", bytes.NewReader(data[split:]), int64(len(data)-split))
			require.NoError(t, err)
			_, err = st.Save("previous", strings.NewReader("old"), 3)
			require.NoError(t, err)
			wrapper := &countedArtifactStorage{ObjectStorage: st, corrupt: scenario == "corrupt candidate"}
			artifact := &actions_model.ActionArtifact{ID: 1, RunID: 1, StoragePath: "previous", FileSize: int64(len(data)), FileCompressedSize: int64(len(data)), Status: actions_model.ArtifactStatusUploadPending}
			digest := sha256.Sum256(data)
			checksum := "sha256:" + hex.EncodeToString(digest[:])
			if scenario == "checksum failure" {
				checksum = "sha256:" + strings.Repeat("0", 64)
			}
			if scenario == "disabled" {
				defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, setting.ArtifactCompressionNone)()
			}
			called := false
			err = mergeAndPublishArtifactWithUpdate(t.Context(), chunks, wrapper, artifact, checksum, func() error {
				called = true
				for _, p := range []string{"chunk-1", "chunk-2", "previous"} {
					_, e := st.Stat(p)
					require.NoError(t, e)
				}
				if scenario == "database failure" {
					return errors.New("injected DB error")
				}
				if scenario == "publication conflict" {
					return actions_model.ErrArtifactPublicationConflict
				}
				return nil
			})
			if scenario == "database failure" || scenario == "publication conflict" || scenario == "checksum failure" {
				require.Error(t, err)
				require.Equal(t, "previous", artifact.StoragePath)
				require.Equal(t, scenario != "checksum failure", called)
				for _, p := range []string{"chunk-1", "chunk-2", "previous"} {
					_, e := st.Stat(p)
					require.NoError(t, e)
				}
				for _, p := range wrapper.saves {
					_, e := st.Stat(p)
					if scenario == "database failure" {
						require.NoError(t, e)
					} else {
						require.Error(t, e)
					}
				}
				return
			}
			require.NoError(t, err)
			require.True(t, called)
			require.Equal(t, scenario == "success", artifact.IsZstdSeekable())
			if scenario == "success" {
				require.Len(t, wrapper.saves, 1)
				require.Equal(t, []string{"chunk-1", "chunk-2", artifact.StoragePath}, wrapper.opens)
			}
			if scenario == "corrupt candidate" {
				require.Len(t, wrapper.saves, 2)
				_, e := st.Stat(wrapper.saves[0])
				require.Error(t, e)
			}
			for _, p := range []string{"chunk-1", "chunk-2", "previous"} {
				_, e := st.Stat(p)
				require.Error(t, e)
			}
			reader, err := actions_service.OpenArtifactReader(st, artifact)
			require.NoError(t, err)
			defer reader.Close()
			actual, err := io.ReadAll(reader)
			require.NoError(t, err)
			require.Equal(t, data, actual)
		})
	}
}

func TestAzureArtifactCandidateSinglePass(t *testing.T) {
	defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, setting.ArtifactCompressionBalanced)()
	for _, scenario := range []string{"compressed", "disabled", "corruption", "wrong checksum", "wrong length"} {
		t.Run(scenario, func(t *testing.T) {
			st, err := storage.NewStorage(setting.LocalStorageType, &setting.Storage{Path: t.TempDir()})
			require.NoError(t, err)
			data := bytes.Repeat([]byte("azure artifact content\n"), 70000)
			const path = "azure-upload"
			_, err = st.Save(path, bytes.NewReader(data), int64(len(data)))
			require.NoError(t, err)
			art := &actions_model.ActionArtifact{StoragePath: path, FileSize: int64(len(data)), FileCompressedSize: int64(len(data))}
			digest := sha256.Sum256(data)
			checksum := "sha256:" + hex.EncodeToString(digest[:])
			if scenario == "wrong checksum" {
				checksum = "sha256:" + strings.Repeat("0", 64)
			}
			if scenario == "wrong length" {
				art.FileSize++
			}
			if scenario == "disabled" {
				defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, setting.ArtifactCompressionNone)()
			}
			wrapper := &countedArtifactStorage{ObjectStorage: st, corrupt: scenario == "corruption"}
			res, err := prepareAzureArtifactCandidate(t.Context(), wrapper, art, checksum)
			if scenario == "wrong checksum" || scenario == "wrong length" {
				require.Error(t, err)
				if scenario == "wrong length" {
					require.Empty(t, wrapper.saves)
				} else {
					require.Len(t, wrapper.saves, 1)
					_, err = st.Stat(wrapper.saves[0])
					require.Error(t, err)
				}
				_, err = st.Stat(path)
				require.NoError(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, scenario == "compressed", res.Compressed)
			rawOpens := 0
			for _, p := range wrapper.opens {
				if p == path {
					rawOpens++
				}
			}
			if scenario == "corruption" {
				require.Equal(t, 2, rawOpens)
				require.Len(t, wrapper.saves, 2)
				_, err = st.Stat(wrapper.saves[0])
				require.Error(t, err)
			} else {
				require.Equal(t, 1, rawOpens)
			}
			require.NotEqual(t, path, art.StoragePath)
			require.Equal(t, res.NewPath, art.StoragePath)
			require.Equal(t, path, res.OldPath)
			_, err = st.Stat(path)
			require.NoError(t, err)
			obj, err := actions_service.OpenArtifactReader(st, art)
			require.NoError(t, err)
			defer obj.Close()
			actual, err := io.ReadAll(obj)
			require.NoError(t, err)
			require.Equal(t, data, actual)
		})
	}
}

func TestStreamingArtifactPublicationRecordsOwnership(t *testing.T) {
	defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, setting.ArtifactCompressionBalanced)()
	st, err := storage.NewStorage(setting.LocalStorageType, &setting.Storage{Path: t.TempDir()})
	require.NoError(t, err)
	data := bytes.Repeat([]byte("artifact publication\n"), 10000)
	_, err = st.Save("input", bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	generation := "1/2/11111111-1111-1111-1111-111111111111"
	artifact := &actions_model.ActionArtifact{ID: 2, RunID: 1, StoragePath: actions_model.ArtifactUploadGenerationPrefix + generation, FileSize: int64(len(data)), FileCompressedSize: int64(len(data)), Status: actions_model.ArtifactStatusUploadPending}
	chunks := []*chunkFileItem{{Path: "input", Start: 0, End: int64(len(data) - 1)}}
	injected := errors.New("lost database connection")
	var candidate string
	err = mergeAndPublishArtifactWithUpdate(t.Context(), chunks, st, artifact, "", func() error { candidate = artifact.StoragePath; return injected })
	require.ErrorIs(t, err, injected)
	require.Equal(t, actions_model.ArtifactUploadGenerationPrefix+generation, artifact.StoragePath)
	require.True(t, strings.HasPrefix(candidate, actions_model.ArtifactPublicationObjectPrefix+generation+"/"))
	_, err = st.Stat(candidate)
	require.NoError(t, err)
	_, err = st.Stat("input")
	require.NoError(t, err)
	tail := strings.TrimPrefix(candidate, actions_model.ArtifactPublicationObjectPrefix)
	attempt, _, ok := strings.Cut(tail, "/artifact.chunk")
	require.True(t, ok)
	_, err = st.Stat(actions_model.ArtifactPublicationMarkerPrefix + attempt)
	require.NoError(t, err)
}

func TestV4AppendCandidatesFailClosed(t *testing.T) {
	st, err := storage.NewStorage(setting.LocalStorageType, &setting.Storage{Path: t.TempDir()})
	require.NoError(t, err)
	art := &actions_model.ActionArtifact{ID: 2, RunID: 1, StoragePath: actions_model.ArtifactUploadGenerationPrefix + "1/2/11111111-1111-1111-1111-111111111111", FileSize: 6, FileCompressedSize: 6}
	save := func(prefix string, start, end int64, data string) string {
		t.Helper()
		p := uploadChunkPath(art.RunID, art.ID, saveUploadChunkOptions{storageDir: art.StoragePath, filenamePrefix: prefix, start: start, end: &end})
		_, err := st.Save(p, strings.NewReader(data), int64(len(data)))
		require.NoError(t, err)
		return p
	}
	a := save("append-22222222-2222-2222-2222-222222222222--", 0, 2, "abc")
	b := save("append-33333333-3333-3333-3333-333333333333--", 3, 5, "def")
	chunks, err := listOrderedChunksForArtifact(st, art, nil)
	require.NoError(t, err)
	require.Len(t, chunks, 2)
	require.Equal(t, a, chunks[0].Path)
	require.Equal(t, b, chunks[1].Path)
	duplicate := save("append-44444444-4444-4444-4444-444444444444--", 0, 2, "XYZ")
	require.NotEqual(t, a, duplicate)
	_, err = listOrderedChunksForArtifact(st, art, nil)
	require.ErrorContains(t, err, "ambiguous append")
	obj, err := st.Open(a)
	require.NoError(t, err)
	data, err := io.ReadAll(obj)
	require.NoError(t, err)
	require.NoError(t, obj.Close())
	require.Equal(t, "abc", string(data))
	require.NoError(t, st.Delete(duplicate))
	extra := save("append-55555555-5555-5555-5555-555555555555--", 6, 8, "ghi")
	_, err = listOrderedChunksForArtifact(st, art, nil)
	require.ErrorContains(t, err, "committed size")
	require.NoError(t, st.Delete(extra))
	require.NoError(t, st.Delete(b))
	_, err = listOrderedChunksForArtifact(st, art, nil)
	require.ErrorContains(t, err, "committed size")
	// Previously uploaded generation chunks remain readable after upgrade.
	save("", 3, 5, "def")
	chunks, err = listOrderedChunksForArtifact(st, art, nil)
	require.NoError(t, err)
	require.Len(t, chunks, 2)
}

func TestAzureDirectPublicationRecordsOwnership(t *testing.T) {
	for _, policy := range []setting.ArtifactCompressionPolicy{setting.ArtifactCompressionNone, setting.ArtifactCompressionBalanced} {
		t.Run(string(policy), func(t *testing.T) {
			defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, policy)()
			st, err := storage.NewStorage(setting.LocalStorageType, &setting.Storage{Path: t.TempDir()})
			require.NoError(t, err)
			generation := "1/2/11111111-1111-1111-1111-111111111111"
			source := actions_model.ArtifactDirectUploadPrefix + generation + "/artifact.chunk"
			data := bytes.Repeat([]byte("direct candidate bytes\n"), 10000)
			_, err = st.Save(source, bytes.NewReader(data), int64(len(data)))
			require.NoError(t, err)
			art := &actions_model.ActionArtifact{RunID: 1, ID: 2, StoragePath: source, FileSize: int64(len(data)), FileCompressedSize: int64(len(data))}
			result, err := prepareAzureArtifactCandidate(t.Context(), st, art, "")
			require.NoError(t, err)
			require.Equal(t, source, result.OldPath)
			require.Equal(t, art.StoragePath, result.NewPath)
			require.Equal(t, policy.IsEnabled(), result.Compressed)
			tail, ok := strings.CutPrefix(art.StoragePath, actions_model.ArtifactDirectPublicationObjectPrefix+generation+"/")
			require.True(t, ok)
			attempt, _, ok := strings.Cut(tail, "/artifact.chunk")
			require.True(t, ok)
			_, err = st.Stat(actions_model.ArtifactDirectPublicationMarkerPrefix + generation + "/" + attempt)
			require.NoError(t, err)
			_, err = st.Stat(source)
			require.NoError(t, err)
		})
	}
}
