// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfstransfer

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/charmbracelet/git-lfs-transfer/transfer"
	"github.com/stretchr/testify/require"
)

type echoBatchBackend struct {
	transfer.Backend
}

func (echoBatchBackend) Batch(_op string, pointers []transfer.BatchItem, _args transfer.Args) ([]transfer.BatchItem, error) {
	return pointers, nil
}

func TestCommandSizeLimit(t *testing.T) {
	packet := func(text string) string { return fmt.Sprintf("%04x%s", len(text)+4, text) }
	item := packet("x 1")
	input := packet("batch") + "0001" + strings.Repeat(item, maxCommandSize/len(item)) + "0000"
	_, processor := newProcessor(strings.NewReader(input), io.Discard, echoBatchBackend{}, newLogger())
	require.ErrorContains(t, processor.ProcessCommands(transfer.UploadOperation), "command is too large")
}
