// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package globallock

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"gitea.dev/modules/test"

	"github.com/go-redsync/redsync/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestRedisLocker(t *testing.T) Locker {
	t.Helper()
	return NewRedisLocker(test.PrepareTestRedis(t))
}

func TestLocker(t *testing.T) {
	t.Run("redis", func(t *testing.T) {
		defer test.MockVariableValue(&redisLockExpiry, 5*time.Second)() // make it shorter for testing
		locker := newTestRedisLocker(t)
		testLocker(t, locker)
		rl, ok := locker.(*redisLocker)
		require.True(t, ok)
		testRedisLocker(t, rl)
		require.NoError(t, rl.Close())
	})
	t.Run("memory", func(t *testing.T) {
		locker := NewMemoryLocker()
		testLocker(t, locker)
		ml, ok := locker.(*memoryLocker)
		require.True(t, ok)
		testMemoryLocker(t, ml)
	})
}

func testLocker(t *testing.T, locker Locker) {
	runTest := func(name string, run func(*testing.T)) {
		t.Run(name, func(t *testing.T) {
			if _, memory := locker.(*memoryLocker); memory {
				synctest.Test(t, run)
			} else {
				run(t)
			}
		})
	}

	runTest("lock", func(t *testing.T) {
		parentCtx := t.Context()
		release, err := locker.Lock(parentCtx, "test")
		defer release()

		assert.NoError(t, err)

		func() {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			release, err := locker.Lock(ctx, "test")
			defer release()

			assert.Error(t, err)
		}()

		release()

		func() {
			release, err := locker.Lock(t.Context(), "test")
			defer release()

			assert.NoError(t, err)
		}()
	})

	runTest("try lock", func(t *testing.T) {
		parentCtx := t.Context()
		ok, release, err := locker.TryLock(parentCtx, "test")
		defer release()

		assert.True(t, ok)
		assert.NoError(t, err)

		func() {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			ok, release, err := locker.TryLock(ctx, "test")
			defer release()

			assert.False(t, ok)
			assert.NoError(t, err)
		}()

		release()

		func() {
			ok, release, _ := locker.TryLock(t.Context(), "test")
			defer release()

			assert.True(t, ok)
		}()
	})

	runTest("wait and acquired", func(t *testing.T) {
		ctx := t.Context()
		release, err := locker.Lock(ctx, "test")
		require.NoError(t, err)

		wg := &sync.WaitGroup{}
		wg.Go(func() {
			started := time.Now()
			release, err := locker.Lock(t.Context(), "test") // should be blocked for seconds
			defer release()
			assert.Greater(t, time.Since(started), time.Second)
			assert.NoError(t, err)
		})

		time.Sleep(2 * time.Second)
		release()

		wg.Wait()
	})

	runTest("multiple release", func(t *testing.T) {
		ctx := t.Context()

		release1, err := locker.Lock(ctx, "test")
		require.NoError(t, err)

		release1()

		release2, err := locker.Lock(ctx, "test")
		defer release2()
		require.NoError(t, err)

		// Call release1 again,
		// it should not panic or block,
		// and it shouldn't affect the other lock
		release1()

		ok, release3, err := locker.TryLock(ctx, "test")
		defer release3()
		require.NoError(t, err)
		// It should be able to acquire the lock;
		// otherwise, it means the lock has been released by release1
		assert.False(t, ok)
	})
}

// testMemoryLocker does specific tests for memoryLocker
func testMemoryLocker(t *testing.T, locker *memoryLocker) {
	// nothing to do
}

// testRedisLocker does specific tests for redisLocker
func testRedisLocker(t *testing.T, locker *redisLocker) {
	defer func() {
		// This case should be tested at the end.
		// Otherwise, it will affect other tests.
		t.Run("close", func(t *testing.T) {
			assert.NoError(t, locker.Close())
			_, err := locker.Lock(t.Context(), "test")
			assert.Error(t, err)
		})
	}()

	t.Run("expired release preserves replacement", func(t *testing.T) {
		const key = "expired-release"
		releaseOld, err := locker.Lock(t.Context(), key)
		require.NoError(t, err)
		defer releaseOld()
		old, ok := locker.mutexM.Load(key)
		require.True(t, ok)
		// Simulate expiry or lost lease while the old caller is still running.
		oldMutex, ok := old.(*redsync.Mutex)
		require.True(t, ok)
		unlocked, err := oldMutex.Unlock()
		require.NoError(t, err)
		require.True(t, unlocked)
		releaseNew, err := locker.Lock(t.Context(), key)
		require.NoError(t, err)
		defer releaseNew()
		replacement, ok := locker.mutexM.Load(key)
		require.True(t, ok)
		require.NotSame(t, old, replacement)
		// A delayed old release must not remove the new lease from renewal tracking.
		releaseOld()
		tracked, ok := locker.mutexM.Load(key)
		require.True(t, ok, "replacement lease must remain tracked")
		require.Same(t, replacement, tracked)
		locker.extendLocks()
		acquired, releaseOther, err := locker.TryLock(t.Context(), key)
		defer releaseOther()
		require.NoError(t, err)
		require.False(t, acquired)
		releaseNew()
		_, ok = locker.mutexM.Load(key)
		require.False(t, ok)
	})

	t.Run("failed extend", func(t *testing.T) {
		release, err := locker.Lock(t.Context(), "test")
		defer release()
		require.NoError(t, err)

		// It simulates that there are some problems with extending like network issues or redis server down.
		v, ok := locker.mutexM.Load("test")
		require.True(t, ok)
		m, ok := v.(*redsync.Mutex)
		require.True(t, ok)
		_, _ = m.Unlock() // release it to make it impossible to extend

		// In current design, callers can't know the lock can't be extended.
		// Just keep this case to improve the test coverage.
	})
}
