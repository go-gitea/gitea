// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestScopedWorkflowCache(t *testing.T) {
	cache := newScopedWorkflowCache(100)
	has := func(repoID int64, sha string) bool {
		_, ok := cache.get(repoID, sha)
		return ok
	}
	cache.add(1, "a", nil, 40)
	cache.add(2, "a", nil, 40)
	assert.True(t, has(1, "a"))

	cache.add(3, "a", nil, 40)
	assert.False(t, has(2, "a"))

	cache.add(1, "b", nil, 60)
	assert.False(t, has(1, "a"))
	assert.True(t, has(3, "a"))

	cache.add(3, "b", nil, 101)
	assert.False(t, has(3, "b"))
	assert.True(t, has(1, "b"))
}
