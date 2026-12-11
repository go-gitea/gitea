// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"gitea.dev/models/dbfs"
	"gitea.dev/models/unittest"
	actions_module "gitea.dev/modules/actions"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/require"
)

type failingLogTransferStorage struct {
	storage.ObjectStorage
	reader io.ReadCloser
}

var errInjectedLogSave = errors.New("injected log storage failure")

func (s *failingLogTransferStorage) Save(_ string, r io.Reader, _ int64) (int64, error) {
	var ok bool
	s.reader, ok = r.(io.ReadCloser)
	if !ok {
		return 0, errors.New("expected closable transfer stream")
	}
	var p [1]byte
	_, err := io.ReadFull(r, p[:])
	if err != nil {
		return 0, err
	}
	return 1, errInjectedLogSave
}

func TestActionsLogTransferFailureClosesPipe(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	const filename = "failed-transfer-test.zst"
	name := actions_module.DBFSPrefix + filename
	payload := bytes.Repeat([]byte("workflow log source data\n"), 20000)
	f, err := dbfs.Create(t.Context(), name)
	require.NoError(t, err)
	n, err := f.Write(payload)
	require.NoError(t, err)
	require.Equal(t, len(payload), n)
	require.NoError(t, f.Close())
	defer func() { _ = dbfs.Remove(t.Context(), name) }()
	st := &failingLogTransferStorage{ObjectStorage: storage.Actions}
	reset := test.MockVariableValue(&storage.Actions, storage.ObjectStorage(st))
	remove, err := actions_module.TransferLogs(t.Context(), filename)
	reset()
	require.NotNil(t, st.reader)
	defer st.reader.Close()
	require.ErrorIs(t, err, errInjectedLogSave)
	require.Nil(t, remove)
	var p [1]byte
	// Save returned after reading a byte: the producer would remain blocked writing
	// the remainder of the compressed frame unless the pipe is explicitly closed.
	_, err = st.reader.Read(p[:])
	require.ErrorIs(t, err, io.ErrClosedPipe)
	f, err = dbfs.Open(t.Context(), name)
	require.NoError(t, err)
	original, err := io.ReadAll(f)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.Equal(t, payload, original)
	remove, err = actions_module.TransferLogs(t.Context(), filename)
	require.NoError(t, err)
	require.NotNil(t, remove)
	archived, err := actions_module.OpenLogs(t.Context(), true, filename)
	require.NoError(t, err)
	actual, err := io.ReadAll(archived)
	require.NoError(t, err)
	require.NoError(t, archived.Close())
	require.Equal(t, payload, actual)
	remove()
	require.NoError(t, storage.Actions.Delete(filename))
}
