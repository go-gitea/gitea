// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pages

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"

	"github.com/stretchr/testify/require"
)

func TestContentRelativePath(t *testing.T) {
	digest := strings.Repeat("0123456789abcdef", 4)
	objectPath, err := ContentRelativePath(123, digest)
	require.NoError(t, err)
	require.Equal(t, "01/23/123/"+digest+".tar.gz", objectPath)
	repoID, parsed, ok := ParseContentRelativePath(objectPath)
	require.True(t, ok)
	require.EqualValues(t, 123, repoID)
	require.Equal(t, digest, parsed)

	for _, invalid := range []string{"", "../" + digest, strings.ToUpper(digest), strings.Repeat("g", 64)} {
		_, err := ContentRelativePath(123, invalid)
		require.ErrorIs(t, err, ErrInvalidContentKey)
	}
	for _, invalid := range []string{
		"01/23/0/" + digest + ".tar.gz",
		"01/23/123/" + digest[:63] + ".tar.gz",
		"00/00/123/" + digest + ".tar.gz",
		objectPath + "/extra",
	} {
		_, _, ok := ParseContentRelativePath(invalid)
		require.False(t, ok, invalid)
	}
}

func TestContentStoreKeepsDigestPathImmutable(t *testing.T) {
	root := t.TempDir()
	backend, err := storage.NewLocalStorage(t.Context(), &setting.Storage{Path: root})
	if err != nil {
		t.Fatal(err)
	}
	store := &ContentStore{store: backend}
	data := []byte("checked Pages content")
	digest := sha256.Sum256(data)
	key := hex.EncodeToString(digest[:])
	for range 2 {
		if err := store.Save(17, key, bytes.NewReader(data), int64(len(data))); err != nil {
			t.Fatalf("save attempt: %v", err)
		}
	}
	p, err := ContentRelativePath(17, key)
	if err != nil {
		t.Fatal(err)
	}
	corrupted := bytes.Repeat([]byte("x"), len(data))
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(p)), corrupted, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(17, key, bytes.NewReader(data), int64(len(data))); err == nil {
		t.Fatal("a corrupted existing digest path was overwritten")
	}
	stored, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, corrupted) {
		t.Fatalf("unexpected object after rejecting corruption: %q", stored)
	}
}
