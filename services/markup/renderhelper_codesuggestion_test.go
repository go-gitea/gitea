// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"testing"

	"gitea.dev/models/unittest"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/test"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderCodeSuggestionOutputLimit(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&maxCodeSuggestionOutputSize, 1)()

	ctx, _ := contexttest.MockContext(t, "/user2/repo1", contexttest.MockContextOption{Render: templates.PageRenderer()})
	contexttest.LoadRepo(t, ctx, 1)
	contexttest.LoadGitRepo(t, ctx)
	defer ctx.Repo.GitRepo.Close()
	anchor := markup.CodeSuggestionAnchor{CommitID: "65f1bf27bc3bf70f64657658635e66094edbcb4d", FilePath: "README.md", StartLine: 1, EndLine: 1}
	first, err := renderCodeSuggestion(ctx, anchor, "changed\n")
	require.NoError(t, err)
	assert.Contains(t, first, "changed")
	second, err := renderCodeSuggestion(ctx, anchor, "changed\n")
	require.NoError(t, err)
	assert.Empty(t, second)
}
