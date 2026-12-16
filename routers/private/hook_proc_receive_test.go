// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package private

import (
	"net/http"
	"testing"

	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/private"
	"gitea.dev/modules/web"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHookProcReceiveNeedsPullRequests(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx, resp := contexttest.MockPrivateContext(t, "/")
	ctx.SetPathParam("owner", "user2")
	ctx.SetPathParam("repo", "repo2")
	RepoAssignment(ctx)
	require.False(t, ctx.Written())
	defer ctx.Repo.GitRepo.Close()

	web.SetForm(ctx, &private.HookOptions{
		UserID:       2,
		RefFullNames: []git.RefName{"refs/for/master"},
	})
	HookProcReceive(ctx)
	assert.Equal(t, http.StatusForbidden, resp.Code, resp.Body.String())
}
