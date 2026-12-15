// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mirror

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestPushMirrorSyncLocks(t *testing.T) {
	var locks pushMirrorSyncLocks

	unlockFirst := locks.lock(1)

	// A sync of a different mirror is not blocked.
	unlockOther := locks.lock(2)
	unlockOther()

	acquired := make(chan func(), 1)
	go func() {
		acquired <- locks.lock(1)
	}()

	select {
	case <-acquired:
		t.Fatal("second sync of the same mirror acquired the lock concurrently")
	case <-time.After(100 * time.Millisecond):
	}

	unlockFirst()

	select {
	case unlockSecond := <-acquired:
		unlockSecond()
	case <-time.After(5 * time.Second):
		t.Fatal("second sync of the same mirror did not acquire the lock after release")
	}

	locks.mu.Lock()
	defer locks.mu.Unlock()
	assert.Empty(t, locks.locks)
}
