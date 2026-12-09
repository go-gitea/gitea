// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfstransfer

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/charmbracelet/git-lfs-transfer/transfer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockBackend struct {
	transfer.Backend
	batches  int
	uploaded int64
}

func (b *mockBackend) Batch(_ string, pointers []transfer.BatchItem, _ transfer.Args) ([]transfer.BatchItem, error) {
	b.batches++
	return pointers, nil
}

func (b *mockBackend) Upload(_ string, _ int64, r io.Reader, _ transfer.Args) (err error) {
	b.uploaded, err = io.Copy(io.Discard, r)
	return err
}

func TestCommandSizeLimit(t *testing.T) {
	const delim, flush = "0001", "0000"
	pkt := func(s string) string {
		return fmt.Sprintf("%04x%s", len(s)+4, s)
	}
	batch := func(size int) string {
		return pkt("batch") + delim + strings.Repeat(pkt("x 1"), size/len(pkt("x 1"))) + flush
	}
	chunk := strings.Repeat("A", 60000)
	chunks := 2 * maxCommandSize / len(chunk)
	putObject := pkt("put-object x") + pkt(fmt.Sprintf("size=%d", chunks*len(chunk))) + delim + strings.Repeat(pkt(chunk), chunks) + flush

	backend, output := &mockBackend{}, &bytes.Buffer{}
	_, p := newProcessor(strings.NewReader(putObject+batch(maxCommandSize/2)+batch(maxCommandSize/2)+batch(2*maxCommandSize)), output, backend, newLogger())
	require.ErrorContains(t, p.ProcessCommands(transfer.UploadOperation), "command is too large")
	assert.EqualValues(t, chunks*len(chunk), backend.uploaded)
	assert.Equal(t, 2, backend.batches)
	assert.Equal(t, 4, strings.Count(output.String(), "status "), output)
}
