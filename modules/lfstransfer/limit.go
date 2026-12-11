// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfstransfer

import (
	"errors"
	"io"
	"sync/atomic"

	"github.com/charmbracelet/git-lfs-transfer/transfer"
)

const maxCommandSize = 1024 * 1024

// HTTP uploads read through commandLimiter from another goroutine.
type commandLimiter struct {
	transfer.Backend
	r io.Reader
	w io.Writer

	used      atomic.Int64
	exceeded  atomic.Bool
	streaming atomic.Bool
}

func (l *commandLimiter) Read(p []byte) (int, error) {
	if l.streaming.Load() {
		return l.r.Read(p)
	}
	remaining := maxCommandSize - l.used.Load()
	if remaining <= 0 {
		l.exceeded.Store(true) // keep the budget exhausted after a partial command
		return 0, errors.New("command is too large")
	}
	n, err := l.r.Read(p[:min(int64(len(p)), remaining)])
	l.used.Add(int64(n))
	return n, err
}

func (l *commandLimiter) Write(p []byte) (int, error) {
	if !l.exceeded.Load() {
		l.used.Store(0)
	}
	return l.w.Write(p)
}

func (l *commandLimiter) Upload(oid string, size int64, r io.Reader, args transfer.Args) error {
	l.streaming.Store(true)
	defer l.streaming.Store(false)
	return l.Backend.Upload(oid, size, r, args)
}
