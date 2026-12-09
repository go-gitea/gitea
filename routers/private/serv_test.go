// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package private

import (
	"net/http"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServCommandRenamedPrivateRepo(t *testing.T) {
	unittest.PrepareTestEnv(t)
	privateRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 6, OwnerName: "user10", IsPrivate: true})
	require.NoError(t, repo_model.NewRedirect(t.Context(), privateRepo.OwnerID, privateRepo.ID, "old-name", privateRepo.Name))

	ctx, resp := contexttest.MockPrivateContext(t, "/serv/command/1/user10/old-name?mode=1&verb=git-upload-pack")
	ctx.SetPathParam("keyid", "1")
	ctx.SetPathParam("owner", "user10")
	ctx.SetPathParam("repo", "old-name")
	ServCommand(ctx)

	assert.Equal(t, http.StatusUnauthorized, resp.Code)
	assert.Contains(t, resp.Body.String(), "user10/old-name")
	assert.NotContains(t, resp.Body.String(), privateRepo.Name)
}
