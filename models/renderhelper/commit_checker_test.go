// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package renderhelper

import (
	"fmt"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/reqctx"

	"github.com/stretchr/testify/assert"
)

func TestCommitCheckerLimit(t *testing.T) {
	unittest.PrepareTestEnv(t)

	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	reqCtx := reqctx.NewRequestContextForTest(t)
	checker := newCommitChecker(reqCtx, repo1)

	assert.True(t, checker.IsCommitIDExisting("65f1bf27bc3bf70f64657658635e66094edbcb4d"))
	assert.Positive(t, checker.checks.duration)
	for i := range maxCommitIDChecks {
		checker.IsCommitIDExisting(fmt.Sprintf("%040x", i))
	}
	assert.Len(t, checker.checks.results, maxCommitIDChecks)
	assert.True(t, checker.IsCommitIDExisting("65f1bf27bc3bf70f64657658635e66094edbcb4d"))
	assert.False(t, checker.IsCommitIDExisting("65f1bf27bc"))
	checker.Close()
	for i := range maxCommitIDChecksPerRequest {
		checker = newCommitChecker(reqCtx, repo1)
		checker.IsCommitIDExisting(fmt.Sprintf("%040x", i))
		checker.Close()
	}
	assert.Len(t, checker.checks.results, maxCommitIDChecksPerRequest)

	checker = newCommitChecker(t.Context(), repo1)
	checker.checks.duration = maxCommitIDCheckDuration
	assert.False(t, checker.IsCommitIDExisting("65f1bf27bc3bf70f64657658635e66094edbcb4d"))
}
