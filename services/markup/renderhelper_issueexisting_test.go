// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"testing"

	"gitea.dev/models/unittest"

	"github.com/stretchr/testify/assert"
)

func TestRenderHelperIsRepoIssueIndexExisting(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	isExisting := FormalRenderHelperFuncs().IsRepoIssueIndexExisting
	assert.True(t, isExisting(t.Context(), 1, 1))
	assert.False(t, isExisting(t.Context(), 1, 999))
	assert.False(t, isExisting(t.Context(), 999, 1))
}
