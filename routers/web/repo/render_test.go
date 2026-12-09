// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"net/http"
	"testing"

	"gitea.dev/models/unittest"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
)

func TestRenderFileTooLarge(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.UI.MaxDisplayFileSize, 10)()

	ctx, resp := contexttest.MockContext(t, "/user2/repo1/render/branch/master/README.md")
	contexttest.LoadRepo(t, ctx, 1)
	contexttest.LoadRepoCommit(t, ctx)
	contexttest.LoadGitRepo(t, ctx)
	defer ctx.Repo.GitRepo.Close()
	ctx.Repo.TreePath = "README.md"
	RenderFile(ctx)
	assert.Equal(t, http.StatusRequestEntityTooLarge, resp.Code)
}
