// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package renderhelper

import (
	"fmt"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"

	"github.com/stretchr/testify/assert"
)

func TestCommitCheckerLimit(t *testing.T) {
	unittest.PrepareTestEnv(t)

	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	checker := newCommitChecker(t.Context(), repo1)
	defer checker.Close()

	assert.True(t, checker.IsCommitIDExisting("65f1bf27bc3bf70f64657658635e66094edbcb4d"))
	for i := range maxCommitIDChecks {
		checker.IsCommitIDExisting(fmt.Sprintf("%040x", i))
	}
	assert.Len(t, checker.commitCache, maxCommitIDChecks)
	assert.True(t, checker.IsCommitIDExisting("65f1bf27bc3bf70f64657658635e66094edbcb4d"))
	assert.False(t, checker.IsCommitIDExisting("65f1bf27bc"))
}
