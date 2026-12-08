// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"sync"
	"testing"

	"gitea.dev/models/db"
	"gitea.dev/models/unittest"

	"github.com/stretchr/testify/require"
)

func TestInitializeTasksVersionScope(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	const owner, repo int64 = 7654321, 7654322
	require.NoError(t, IncreaseTaskVersion(ctx, 0, 0))
	global, err := GetTasksVersionByScope(ctx, 0, 0)
	require.NoError(t, err)
	version, err := GetOrInitializeTasksVersionByScope(ctx, owner, 0)
	require.NoError(t, err)
	require.EqualValues(t, 1, version)
	version, err = GetOrInitializeTasksVersionByScope(ctx, 0, repo)
	require.NoError(t, err)
	require.EqualValues(t, 1, version)
	again, err := GetTasksVersionByScope(ctx, 0, 0)
	require.NoError(t, err)
	require.Equal(t, global, again)
	require.NoError(t, IncreaseTaskVersion(ctx, owner, repo))
	again, err = GetTasksVersionByScope(ctx, 0, 0)
	require.NoError(t, err)
	require.Equal(t, global+1, again)
	for _, scope := range [][2]int64{{owner, 0}, {0, repo}} {
		v, err := GetOrInitializeTasksVersionByScope(ctx, scope[0], scope[1])
		require.NoError(t, err)
		require.EqualValues(t, 2, v)
	}
	// A zero-valued existing row is repaired without changing another scope.
	_, err = db.GetEngine(ctx).Exec("UPDATE action_tasks_version SET version=0 WHERE owner_id=? AND repo_id=?", owner, 0)
	require.NoError(t, err)
	version, err = GetOrInitializeTasksVersionByScope(ctx, owner, 0)
	require.NoError(t, err)
	require.EqualValues(t, 1, version)
}

func TestTasksVersionConcurrentInitializeAndBump(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	const repo int64 = 7654323
	const n = 8
	// Concurrent first polls may race with first job notification. Each real
	// notification must survive; initialization must never reset a positive version.
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, 2*n)
	for range n {
		wg.Go(func() { <-start; _, err := GetOrInitializeTasksVersionByScope(ctx, 0, repo); results <- err })
		wg.Go(func() { <-start; results <- upsertTasksVersion(ctx, 0, repo, true) })
	}
	close(start)
	wg.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	version, err := GetTasksVersionByScope(ctx, 0, repo)
	require.NoError(t, err)
	require.GreaterOrEqual(t, version, int64(n))
	require.LessOrEqual(t, version, int64(n+1))
}
