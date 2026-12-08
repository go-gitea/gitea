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
