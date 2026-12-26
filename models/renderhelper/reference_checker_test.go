// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package renderhelper_test

import (
	"testing"

	"gitea.dev/models/renderhelper"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/markup"

	_ "gitea.dev/models/issues"

	"github.com/stretchr/testify/assert"
)

func TestNonexistentIssueReferences(t *testing.T) {
	unittest.PrepareTestEnv(t)
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	repo.NumIssues = 0
	assert.EqualValues(t,
		`<a href="/user2/repo1/issues/1" class="ref-issue">#1</a> #0 <a href="/user2/repo2/issues/6" class="ref-issue">user2/repo2#6</a> closes #6, `+
			`<span class="issue-keyword">closes</span> <a href="/user2/repo1/issues/5" class="ref-issue">#5</a> User2/Repo1#6`,
		markup.PostProcessCommitMessage(renderhelper.NewRenderContextRepoComment(t.Context(), repo),
			"#1 #0 user2/repo2#6 closes #6, closes #5 User2/Repo1#6"))
}
