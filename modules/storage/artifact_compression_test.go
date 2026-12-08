// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package storage

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"testing"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArtifactStorageCompression(t *testing.T) {
	st, err := NewStorage(setting.LocalStorageType, &setting.Storage{Path: t.TempDir()})
	require.NoError(t, err)
	defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, "balanced")()
	defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompressionMaxSize, int64(8*1024*1024))()
	original := bytes.Repeat([]byte("repeated test report line\n"), 100000)
	random := make([]byte, 1024*1024)
	_, err = rand.Read(random)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, mode string
		data       []byte
		compressed bool
	}{
		{"disabled", "none", original, false},
		{"balanced", "balanced", original, true},
		{"maximum", "maximum", original, true},
		{"random", "maximum", random, false},
		{"small", "maximum", []byte("small"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, tc.mode)()
			path := tc.name + ".chunk"
			_, err := st.Save(path, bytes.NewReader(tc.data), int64(len(tc.data)))
			require.NoError(t, err)
			stored := CompressArtifact(st, path, int64(len(tc.data)))
			require.Equal(t, tc.compressed, IsCompressedArtifact(stored))
			physical, err := st.Stat(stored)
			require.NoError(t, err)
			if tc.compressed {
				require.Less(t, physical.Size(), int64(len(tc.data))*99/100)
				_, err = st.Stat(path)
				require.Error(t, err)
				t.Logf("uploaded=%d stored=%d", len(tc.data), physical.Size())
			} else {
				require.Equal(t, int64(len(tc.data)), physical.Size())
			}
			setting.Actions.ArtifactStorageCompression = "none"
			obj, err := OpenArtifact(st, stored)
			require.NoError(t, err)
			defer obj.Close()
			logical, err := obj.Stat()
			require.NoError(t, err)
			require.Equal(t, int64(len(tc.data)), logical.Size())
			got, err := io.ReadAll(obj)
			require.NoError(t, err)
			require.Equal(t, tc.data, got)
			if tc.compressed {
				start := int64(1024*1024 - 17)
				_, err = obj.Seek(start, io.SeekStart)
				require.NoError(t, err)
				part := make([]byte, 64)
				_, err = io.ReadFull(obj, part)
				require.NoError(t, err)
				assert.Equal(t, tc.data[start:start+64], part)
			}
		})
	}
	t.Run("size limit", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompressionMaxSize, int64(128*1024))()
		_, err := st.Save("large.chunk", bytes.NewReader(original), int64(len(original)))
		require.NoError(t, err)
		require.Equal(t, "large.chunk", CompressArtifact(st, "large.chunk", int64(len(original))))
	})
	t.Run("busy", func(t *testing.T) {
		artifactCompressionSlot <- struct{}{}
		defer func() { <-artifactCompressionSlot }()
		_, err := st.Save("busy.chunk", bytes.NewReader(original), int64(len(original)))
		require.NoError(t, err)
		require.Equal(t, "busy.chunk", CompressArtifact(st, "busy.chunk", int64(len(original))))
	})
}

type artifactFailSaveStorage struct{ ObjectStorage }

func (s artifactFailSaveStorage) Save(path string, r io.Reader, size int64) (int64, error) {
	if IsCompressedArtifact(path) {
		return 0, errors.New("injected storage write failure")
	}
	return s.ObjectStorage.Save(path, r, size)
}

type artifactCorruptSaveStorage struct{ ObjectStorage }

func (s artifactCorruptSaveStorage) Save(path string, r io.Reader, size int64) (int64, error) {
	if IsCompressedArtifact(path) {
		return s.ObjectStorage.Save(path, bytes.NewReader(make([]byte, size)), size)
	}
	return s.ObjectStorage.Save(path, r, size)
}

func TestArtifactCompressionFallbackAndZip(t *testing.T) {
	st, err := NewStorage(setting.LocalStorageType, &setting.Storage{Path: t.TempDir()})
	require.NoError(t, err)
	defer test.MockVariableValue(&setting.Actions.ArtifactStorageCompression, "maximum")()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	file, err := zw.CreateHeader(&zip.FileHeader{Name: "report.txt", Method: zip.Store})
	require.NoError(t, err)
	content := bytes.Repeat([]byte("test report\n"), 100000)
	_, err = file.Write(content)
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	data := b.Bytes()
	_, err = st.Save("report.chunk", bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	require.Equal(t, "report.chunk", CompressArtifact(artifactFailSaveStorage{st}, "report.chunk", int64(len(data))))
	require.Equal(t, "report.chunk", CompressArtifact(artifactCorruptSaveStorage{st}, "report.chunk", int64(len(data))))
	_, err = st.Stat("report.chunk.zst")
	require.Error(t, err)
	obj, err := OpenArtifact(st, "report.chunk")
	require.NoError(t, err)
	got, err := io.ReadAll(obj)
	require.NoError(t, err)
	require.NoError(t, obj.Close())
	require.Equal(t, data, got)
	path := CompressArtifact(st, "report.chunk", int64(len(data)))
	require.True(t, IsCompressedArtifact(path))
	obj, err = OpenArtifact(st, path)
	require.NoError(t, err)
	defer obj.Close()
	zr, err := zip.NewReader(&artifactTestReaderAt{obj}, int64(len(data)))
	require.NoError(t, err)
	require.Len(t, zr.File, 1)
	f, err := zr.File[0].Open()
	require.NoError(t, err)
	defer f.Close()
	got, err = io.ReadAll(f)
	require.NoError(t, err)
	require.Equal(t, content, got)
}

type artifactTestReaderAt struct{ io.ReadSeeker }

func (r *artifactTestReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if _, err := r.Seek(off, io.SeekStart); err != nil {
		return 0, err
	}
	return io.ReadFull(r, p)
}
