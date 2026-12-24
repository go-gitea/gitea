// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"

	deploykey_model "gitea.dev/models/deploykey"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git/gitcmd"
	lfs_module "gitea.dev/modules/lfs"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeployTokenGitHTTP(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		otherRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
		readKey, err := deploykey_model.AddDeployKeyToken(t.Context(), repo.ID, "read", perm.AccessModeRead, 0)
		require.NoError(t, err)
		writeKey, err := deploykey_model.AddDeployKeyToken(t.Context(), repo.ID, "write", perm.AccessModeWrite, 0)
		require.NoError(t, err)

		requestAs := func(t *testing.T, token, path string, expected int) {
			MakeRequest(t, NewRequest(t, "GET", path).AddBasicAuth("deploy-token", token), expected)
		}

		t.Run("Clone", func(t *testing.T) {
			requestAs(t, readKey.Token, "/"+repo.FullName()+"/info/refs?service=git-upload-pack", http.StatusOK)
		})
		t.Run("PushWithReadToken", func(t *testing.T) {
			pushURL := *u
			pushURL.Path = "/" + repo.FullName() + ".git"
			pushURL.User = url.UserPassword("deploy-token", readKey.Token)
			_, _, err := gitcmd.NewCommand("push").AddDynamicArguments(pushURL.String(), "HEAD:refs/heads/read-token-push").WithRepo(repo).RunStdString(t.Context())
			require.Error(t, err)
			assert.Contains(t, err.Stderr(), "User permission denied for writing.")
		})
		t.Run("PushWithWriteToken", func(t *testing.T) {
			requestAs(t, writeKey.Token, "/"+repo.FullName()+"/info/refs?service=git-receive-pack", http.StatusOK)
		})
		t.Run("OtherRepo", func(t *testing.T) {
			requestAs(t, readKey.Token, "/"+otherRepo.FullName()+"/info/refs?service=git-upload-pack", http.StatusNotFound)
		})
		t.Run("UnknownToken", func(t *testing.T) {
			requestAs(t, deploykey_model.DeployTokenPrefix+"0123456789abcdef", "/"+repo.FullName()+"/info/refs?service=git-upload-pack", http.StatusUnauthorized)
		})
		t.Run("RejectedOutsideGitHTTP", func(t *testing.T) {
			// the owner of the repo would be able to read it, the token must not act as that owner
			requestAs(t, readKey.Token, "/api/v1/repos/"+repo.FullName(), http.StatusUnauthorized)
		})

		t.Run("LFS", func(t *testing.T) {
			defer test.MockVariableValue(&setting.LFS.StartServer, true)()

			batchAs := func(t *testing.T, token, repoName, operation string, expected int) {
				req := NewRequestWithJSON(t, "POST", "/"+repoName+"/info/lfs/objects/batch", lfs_module.BatchRequest{Operation: operation}).
					AddBasicAuth("deploy-token", token).
					SetHeader("Accept", lfs_module.AcceptHeader).
					SetHeader("Content-Type", lfs_module.MediaType)
				MakeRequest(t, req, expected)
			}

			batchAs(t, readKey.Token, repo.FullName(), "download", http.StatusOK)
			batchAs(t, readKey.Token, repo.FullName(), "upload", http.StatusForbidden)
			batchAs(t, writeKey.Token, repo.FullName(), "upload", http.StatusOK)
			batchAs(t, readKey.Token, otherRepo.FullName(), "download", http.StatusNotFound)
		})
	})
}

func TestDeployKeyExpiryWeb(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	const link = "/user2/repo1/settings/keys"
	session := loginUser(t, "user2")
	post := func(path string, values map[string]string, status int) {
		session.MakeRequest(t, NewRequestWithValues(t, "POST", link+path, values), status)
	}
	const sshKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAICV0MGX/W9IvLA4FXpIuUcdDcbj5KX4syHgsTy7soVgf"

	post("", map[string]string{"title": "ssh", "content": sshKey, "expires": "2020-01-01"}, http.StatusBadRequest)
	post("", map[string]string{"title": "ssh", "content": sshKey, "expires": "2099-01-02"}, http.StatusOK)
	key := unittest.AssertExistsAndLoadBean(t, &deploykey_model.DeployKey{RepoID: 1, Name: "ssh"})
	assert.Equal(t, "2099-01-02", key.ExpiresUnix.FormatDate())

	post("/generate-token", map[string]string{"title": "token", "expires": "2020-01-01"}, http.StatusBadRequest)
	post("/generate-token", map[string]string{"title": "token", "expires": "2099-01-02"}, http.StatusOK)
	token := unittest.AssertExistsAndLoadBean(t, &deploykey_model.DeployKey{RepoID: 1, Name: "token"})
	doc := NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", link), http.StatusOK).Body)
	button := doc.Find(fmt.Sprintf(`button[data-modal-form\.url="%s/regenerate-token?id=%d"]`, link, token.ID))
	assert.Equal(t, "2099-01-02", button.AttrOr("data-modal-expires", ""))

	regenerateLink := fmt.Sprintf("/regenerate-token?id=%d", token.ID)
	post(regenerateLink, map[string]string{"expires": "2020-01-01"}, http.StatusBadRequest)
	post(regenerateLink, map[string]string{"expires": "2099-03-04"}, http.StatusOK)
	assert.Equal(t, "2099-03-04", unittest.AssertExistsAndLoadBean(t, &deploykey_model.DeployKey{ID: token.ID}).ExpiresUnix.FormatDate())
}
