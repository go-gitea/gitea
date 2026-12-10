// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"net/http"
	"testing"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/services/contexttest"
	mirror_service "gitea.dev/services/mirror"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreatePushMirrorUsesCallerPermission(t *testing.T) {
	defer test.MockVariableValue(&setting.ImportLocalPaths, true)()
	ctx, resp := contexttest.MockAPIContext(t, "user2/repo1")
	ctx.Doer = &user_model.User{}
	ctx.ContextUser = &user_model.User{AllowImportLocal: true}

	CreatePushMirror(ctx, &api.CreatePushMirrorOption{RemoteAddress: "local-mirror", Interval: "0"})

	assert.Equal(t, http.StatusUnauthorized, resp.Code)
}

func TestUpdateMirrorCredentials(t *testing.T) {
	unittest.PrepareTestEnv(t)

	mirrorRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5})
	mirror := unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: 5})
	for remote, expected := range map[string]string{
		"https://secret-token:@example.com/user2/repo1.git": "https://new-password:@example.com/user2/repo1.git",
		"https://example.com/user2/repo1.git":               "https://:new-password@example.com/user2/repo1.git",
	} {
		require.NoError(t, mirror_service.UpdateAddress(t.Context(), mirror, remote))
		mirrorRepo.OriginalURL = "https://other.example.com/user2/repo1.git"
		require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(t.Context(), mirrorRepo, "original_url"))

		ctx, _ := contexttest.MockAPIContext(t, mirrorRepo.Link())
		contexttest.LoadUser(t, ctx, 2)
		contexttest.LoadRepo(t, ctx, mirrorRepo.ID)
		require.NoError(t, updateMirror(ctx, api.EditRepoOption{MirrorPassword: new("new-password")}))
		remoteURL, err := git.ParseRemoteAddressURL(t.Context(), mirrorRepo, mirror.GetRemoteName())
		require.NoError(t, err)
		assert.Equal(t, expected, remoteURL.String())
		assert.Equal(t, "https://example.com/user2/repo1.git", unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: mirrorRepo.ID}).RemoteAddress)
	}
}

func TestAddPushMirrorDisabled(t *testing.T) {
	defer test.MockVariableValue(&setting.Mirror.DisableNewPush, true)()
	ctx, resp := contexttest.MockAPIContext(t, "user2/repo1")

	AddPushMirror(ctx)

	assert.Equal(t, http.StatusForbidden, resp.Code)
	assert.Contains(t, resp.Body.String(), "the site administrator has disabled the creation of new push mirrors")
}

// TestPushMirrorSync verifies the endpoint attempts every push mirror instead
// of aborting on the first failure, reporting all failed remotes with a 422.
// Each remote name is not a configured git remote, so SyncPushMirror fails fast
// without any network access.
func TestPushMirrorSync(t *testing.T) {
	unittest.PrepareTestEnv(t)
	defer test.MockVariableValue(&setting.Mirror.Enabled, true)()

	for _, remoteName := range []string{"broken_remote_1", "broken_remote_2"} {
		assert.NoError(t, db.Insert(t.Context(), &repo_model.PushMirror{RepoID: 1, RemoteName: remoteName}))
	}

	ctx, resp := contexttest.MockAPIContext(t, "user2/repo1")
	contexttest.LoadRepo(t, ctx, 1)

	PushMirrorSync(ctx)

	assert.Equal(t, http.StatusUnprocessableEntity, ctx.Resp.WrittenStatus())
	assert.Contains(t, resp.Body.String(), "broken_remote_1")
	assert.Contains(t, resp.Body.String(), "broken_remote_2")
}
