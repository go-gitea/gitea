// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package internal

import (
	"context"
	"errors"
	"runtime/pprof"
	"time"

	"gitea.dev/modules/graceful"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
)

// StartStartupWatchdog monitors an indexer initialization channel and logs/cancels on shutdown, failure, or timeout.
func StartStartupWatchdog(ctx context.Context, name string, waitCh <-chan time.Duration, onShutdown, onClosed, onTimeout func()) {
	if setting.Indexer.StartupTimeout <= 0 {
		return
	}
	go func() {
		pprof.SetGoroutineLabels(ctx)
		timeout := setting.Indexer.StartupTimeout
		if graceful.GetManager().IsChild() && setting.GracefulHammerTime > 0 {
			timeout += setting.GracefulHammerTime
		}
		select {
		case <-graceful.GetManager().IsShutdown():
			log.Warn("Shutdown before %s completed initialization", name)
			if onShutdown != nil {
				onShutdown()
			}
		case duration, ok := <-waitCh:
			if !ok {
				log.Warn("%s Initialization failed", name)
				if onClosed != nil {
					onClosed()
				}
				return
			}
			log.Info("%s Initialization took %v", name, duration)
		case <-time.After(timeout):
			if onTimeout != nil {
				onTimeout()
			}
			log.Fatal("%s Initialization timed-out after: %v", name, timeout)
		}
	}()
}

// Indexer defines an basic indexer interface
type Indexer interface {
	// Init initializes the indexer
	// returns true if the index was opened/existed (with data populated), false if it was created/not-existed (with no data)
	Init(ctx context.Context) (bool, error)
	// Ping checks if the indexer is available
	Ping(ctx context.Context) error
	// Close closes the indexer
	Close()
}

// NewDummyIndexer returns a dummy indexer
func NewDummyIndexer() Indexer {
	return &dummyIndexer{}
}

type dummyIndexer struct{}

func (d *dummyIndexer) Init(ctx context.Context) (bool, error) {
	return false, errors.New("indexer is not ready")
}

func (d *dummyIndexer) Ping(ctx context.Context) error {
	return errors.New("indexer is not ready")
}

func (d *dummyIndexer) Close() {}
