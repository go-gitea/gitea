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
	content string
}

func (s *readFullStorage) Save(_path string, reader io.Reader, size int64) (int64, error) {
	if size == 0 {
		return 0, nil
	}
	buf := make([]byte, size+1)
	if n, err := io.ReadFull(reader, buf); int64(n) != size {
		return 0, err
	}
	s.content = string(buf[:size])
	return size, nil
}

func (s *readFullStorage) Delete(_path string) error {
	s.content = ""
	return nil
}

func TestContentStorePut(t *testing.T) {
	const content = "valid content"
	pointer, err := GeneratePointer(strings.NewReader(content))
	require.NoError(t, err)
	store := &readFullStorage{}
	contentStore := &ContentStore{ObjectStorage: store}

	assert.ErrorIs(t, contentStore.Put(pointer, io.MultiReader(strings.NewReader(content), iotest.ErrReader(io.ErrUnexpectedEOF))), io.ErrUnexpectedEOF)
	assert.ErrorIs(t, contentStore.Put(pointer, strings.NewReader("wrong content")), ErrHashMismatch)
	assert.Equal(t, content, store.content)
	assert.ErrorIs(t, contentStore.Put(Pointer{Oid: pointer.Oid}, strings.NewReader("")), ErrHashMismatch)
}

func TestVerifyContent(t *testing.T) {
	const content = "valid content"
	pointer, err := GeneratePointer(strings.NewReader(content))
	require.NoError(t, err)
	require.NoError(t, VerifyContent(pointer, strings.NewReader(content)))
	reader := io.MultiReader(strings.NewReader(content), strings.NewReader("extra"), iotest.ErrReader(io.ErrUnexpectedEOF))
	assert.ErrorIs(t, VerifyContent(pointer, reader), ErrSizeMismatch)
}
