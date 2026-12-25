// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"bytes"
	"io"
	"testing"

	"gitea.dev/modules/zstd"

	"github.com/stretchr/testify/require"
)

func TestLogCodecCompatibility(t *testing.T) {
	data := bytes.Repeat([]byte("2026-12-08T12:00:00.0000000Z workflow output and status\n"), 10000)
	var baseline, actual bytes.Buffer
	w, err := zstd.NewSeekableWriter(&baseline, logZstdBlockSize)
	require.NoError(t, err)
	_, err = w.Write(data)
	require.NoError(t, err)
	require.NoError(t, w.Close())
	require.NoError(t, transferCompressedLog(bytes.NewReader(data), func(r io.Reader) error { _, err := io.Copy(&actual, r); return err }))
	require.Equal(t, baseline.Bytes(), actual.Bytes())
	r, err := zstd.NewSeekableReader(bytes.NewReader(actual.Bytes()), zstd.WithDecoderConcurrency(1))
	require.NoError(t, err)
	defer r.Close()
	_, err = r.Seek(int64(logZstdBlockSize-31), io.SeekStart)
	require.NoError(t, err)
	got := make([]byte, 100)
	_, err = io.ReadFull(r, got)
	require.NoError(t, err)
	require.Equal(t, data[logZstdBlockSize-31:logZstdBlockSize+69], got)
}
