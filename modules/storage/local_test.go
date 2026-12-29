// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package storage

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.dev/modules/setting"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalStorage(t *testing.T) {
	objStore, err := NewStorage(setting.LocalStorageType, &setting.Storage{Path: t.TempDir()})
	require.NoError(t, err)
	testStorageGeneral(t, objStore)
}

func TestBuildLocalPath(t *testing.T) {
	kases := []struct {
		path     string
		expected string
	}{
		{
			"0/a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a14",
			"0/a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a14",
		},
		{
			"/0/a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a14",
			"0/a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a14",
		},
		{
			"../0/a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a14",
			"0/a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a14",
		},
		{
			"0\\a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a14",
			"0/a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a14",
		},
		{
			"a/../0/a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a14",
			"0/a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a14",
		},
		{
			"a\\..\\0/a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a14",
			"0/a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a14",
		},
		{"", "."},
		{"/", "."},
		{"..", "."},
	}

	storage := LocalStorage{}
	for _, k := range kases {
		t.Run(k.path, func(t *testing.T) {
			assert.Equal(t, k.expected, storage.buildLocalPath(k.path))
		})
	}
}

func TestLocalStorageSymlink(t *testing.T) {
	baseDir := t.TempDir()
	outsideDir := filepath.Join(baseDir, "outside")
	require.NoError(t, os.MkdirAll(outsideDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(outsideDir, "file"), []byte("outside"), 0o644))

	// the storage root itself can be a symlink
	require.NoError(t, os.MkdirAll(filepath.Join(baseDir, "real"), 0o755))
	rootDir := filepath.Join(baseDir, "storage")
	if err := os.Symlink(filepath.Join(baseDir, "real"), rootDir); err != nil {
		t.Skipf("unable to create symlink: %v", err)
	}
	st, err := NewLocalStorage(t.Context(), &setting.Storage{Path: rootDir})
	require.NoError(t, err)
	testStorageAccess(t, st)

	// symlinks inside the storage root can't lead to a file outside
	require.NoError(t, os.Symlink(outsideDir, filepath.Join(rootDir, "dir")))
	require.NoError(t, os.Symlink(filepath.Join(outsideDir, "file"), filepath.Join(rootDir, "link")))
	for _, path := range []string{"dir/file", "link"} {
		_, err = st.Open(path)
		require.Error(t, err)
		_, err = st.Stat(path)
		require.Error(t, err)
	}
	_, err = st.Save("dir/new", strings.NewReader("new"), -1)
	require.Error(t, err)
	require.Error(t, st.Delete("dir/file"))

	entries, err := os.ReadDir(outsideDir)
	require.NoError(t, err)
	require.Len(t, entries, 1)

	// a symlink itself can be replaced or deleted
	_, err = st.Save("link", strings.NewReader("new"), -1)
	require.NoError(t, err)
	require.NoError(t, st.Delete("link"))
	content, err := os.ReadFile(filepath.Join(outsideDir, "file"))
	require.NoError(t, err)
	assert.Equal(t, "outside", string(content))
}

func TestLocalStorageDelete(t *testing.T) {
	rootDir := t.TempDir()
	st, err := NewLocalStorage(t.Context(), &setting.Storage{Path: rootDir})
	require.NoError(t, err)

	assertExists := func(t *testing.T, path string, exists bool) {
		_, err = os.Stat(rootDir + "/" + path)
		if exists {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, fs.ErrNotExist)
		}
	}

	_, err = st.Save("dir/sub1/1-a.txt", strings.NewReader(""), -1)
	require.NoError(t, err)
	_, err = st.Save("dir/sub1/1-b.txt", strings.NewReader(""), -1)
	require.NoError(t, err)
	_, err = st.Save("dir/sub2/2-a.txt", strings.NewReader(""), -1)
	require.NoError(t, err)

	assertExists(t, "dir/sub1/1-a.txt", true)
	assertExists(t, "dir/sub1/1-b.txt", true)
	assertExists(t, "dir/sub2/2-a.txt", true)

	require.NoError(t, st.Delete("dir/sub1/1-a.txt"))
	assertExists(t, "dir/sub1", true)
	assertExists(t, "dir/sub1/1-a.txt", false)
	assertExists(t, "dir/sub1/1-b.txt", true)
	assertExists(t, "dir/sub2/2-a.txt", true)

	require.NoError(t, st.Delete("dir/sub1/1-b.txt"))
	assertExists(t, ".", true)
	assertExists(t, "dir/sub1", false)
	assertExists(t, "dir/sub1/1-a.txt", false)
	assertExists(t, "dir/sub1/1-b.txt", false)
	assertExists(t, "dir/sub2/2-a.txt", true)

	require.NoError(t, st.Delete("dir/sub2/2-a.txt"))
	assertExists(t, ".", true)
	assertExists(t, "dir", false)
}
