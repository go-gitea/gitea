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

// s3LikeStorage saves like the S3 client: it stores the object once it has all bytes and ignores
// a read error that came with or after them, and it does not read an empty object at all.
type s3LikeStorage struct {
	storage.ObjectStorage
	objects map[string]string
}

func (s *s3LikeStorage) Save(path string, reader io.Reader, size int64) (int64, error) {
	buf := make([]byte, size+1)
	if size > 0 {
		if n, err := io.ReadFull(reader, buf); int64(n) != size {
			return 0, err
		}
	}
	s.objects[path] = string(buf[:size])
	return size, nil
}

func (s *s3LikeStorage) Delete(path string) error {
	delete(s.objects, path)
	return nil
}

func TestContentStorePut(t *testing.T) {
	const content = "valid content"
	pointer, err := GeneratePointer(strings.NewReader(content))
	require.NoError(t, err)

	// the stored object is shared by all repositories, a failed upload must neither replace nor delete it
	for _, c := range []struct {
		name    string
		pointer Pointer
		reader  io.Reader
		err     error
	}{
		{"wrong content", pointer, strings.NewReader("wrong content"), ErrHashMismatch},
		{"read error after the content", pointer, io.MultiReader(strings.NewReader(content), iotest.ErrReader(io.ErrUnexpectedEOF)), io.ErrUnexpectedEOF},
		{"empty object", Pointer{Oid: pointer.Oid}, strings.NewReader(""), ErrHashMismatch},
	} {
		t.Run(c.name, func(t *testing.T) {
			store := &s3LikeStorage{objects: map[string]string{}}
			contentStore := &ContentStore{ObjectStorage: store}
			require.NoError(t, contentStore.Put(pointer, strings.NewReader(content)))
			assert.ErrorIs(t, contentStore.Put(c.pointer, c.reader), c.err)
			assert.Equal(t, content, store.objects[pointer.RelativePath()])
		})
	}
}

func TestVerifyContent(t *testing.T) {
	const content = "valid content"
	pointer, err := GeneratePointer(strings.NewReader(content))
	require.NoError(t, err)
	require.NoError(t, VerifyContent(pointer, strings.NewReader(content)))
	reader := io.MultiReader(strings.NewReader(content), strings.NewReader("extra"), iotest.ErrReader(io.ErrUnexpectedEOF))
	assert.ErrorIs(t, VerifyContent(pointer, reader), ErrSizeMismatch)
}
