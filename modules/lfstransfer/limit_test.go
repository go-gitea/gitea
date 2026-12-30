// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfstransfer

import (
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/charmbracelet/git-lfs-transfer/transfer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type echoBatchBackend struct {
	transfer.Backend
}

func (echoBatchBackend) Batch(_op string, pointers []transfer.BatchItem, _args transfer.Args) ([]transfer.BatchItem, error) {
	return pointers, nil
}

func (echoBatchBackend) Upload(_oid string, _size int64, r io.Reader, _args transfer.Args) error {
	_, err := io.Copy(io.Discard, r)
	return err
}

func TestCommandSizeLimit(t *testing.T) {
	packet := func(text string) string { return fmt.Sprintf("%04x%s", len(text)+4, text) }
	item := packet("x 1")
	input := packet("batch") + "0001" + strings.Repeat(item, maxCommandSize/len(item)) + "0000"
	_, processor := newProcessor(strings.NewReader(input), io.Discard, echoBatchBackend{}, newLogger())
	require.ErrorContains(t, processor.ProcessCommands(transfer.UploadOperation), "command is too large")

	// object data does not count
	dataPacket := strings.Repeat("a", 32*1024)
	dataPackets := 2 * maxCommandSize / len(dataPacket)
	oid := sha256.Sum256([]byte(strings.Repeat(dataPacket, dataPackets)))
	input = packet(fmt.Sprintf("put-object %x", oid)) + packet(fmt.Sprintf("size=%d", dataPackets*len(dataPacket))) + "0001" +
		strings.Repeat(packet(dataPacket), dataPackets) + "0000"
	output := &strings.Builder{}
	_, processor = newProcessor(strings.NewReader(input), output, echoBatchBackend{}, newLogger())
	require.NoError(t, processor.ProcessCommands(transfer.UploadOperation))
	assert.Contains(t, output.String(), "status 200")
}
