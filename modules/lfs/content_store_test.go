// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfs

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"gitea.dev/modules/storage"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type readFullStorage struct {
	storage.ObjectStorage
	objects map[string]string
}

func (s *readFullStorage) Save(path string, r io.Reader, size int64) (int64, error) {
	buf := make([]byte, size+1)
	if n, err := io.ReadFull(r, buf); int64(n) != size {
		return 0, err
	}
	s.objects[path] = string(buf[:size])
	return size, nil
}

func (s *readFullStorage) Delete(path string) error {
	delete(s.objects, path)
	return nil
}

type dataErrReader string

func (r dataErrReader) Read(b []byte) (int, error) { return copy(b, r), io.ErrUnexpectedEOF }

func TestContentStorePut(t *testing.T) {
	content := "valid content"
	pointer, err := GeneratePointer(strings.NewReader(content))
	require.NoError(t, err)
	emptyPointer, err := GeneratePointer(strings.NewReader(""))
	require.NoError(t, err)

	store := &readFullStorage{objects: map[string]string{}}
	contentStore := &ContentStore{ObjectStorage: store}
	require.NoError(t, contentStore.Put(pointer, strings.NewReader(content)))
	require.NoError(t, contentStore.Put(emptyPointer, strings.NewReader("")))
	assert.ErrorIs(t, contentStore.Put(pointer, dataErrReader(content)), io.ErrUnexpectedEOF)
	assert.ErrorIs(t, contentStore.Put(pointer, io.MultiReader(strings.NewReader(content), iotest.ErrReader(io.ErrUnexpectedEOF))), io.ErrUnexpectedEOF)
	assert.ErrorIs(t, contentStore.Put(pointer, strings.NewReader("wrong content")), ErrHashMismatch)
	assert.ErrorIs(t, contentStore.Put(Pointer{Oid: pointer.Oid, Size: 0}, strings.NewReader("")), ErrHashMismatch)
	assert.Equal(t, map[string]string{pointer.RelativePath(): content, emptyPointer.RelativePath(): ""}, store.objects)
}
