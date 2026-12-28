// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	auth_model "gitea.dev/models/auth"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	api "gitea.dev/modules/structs"
	files_service "gitea.dev/services/repository/files"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPICherryPickAndRevert(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, _ *url.URL) {
		user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		session := loginUser(t, "user2")
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

		renamed, err := files_service.ChangeRepoFiles(t.Context(), repo1, user2, &files_service.ChangeRepoFilesOptions{
			NewBranch: "renamed",
			Message:   "rename",
			Files:     []*files_service.ChangeRepoFile{{Operation: "rename", FromTreePath: "README.md", TreePath: "renamed.md"}},
		})
		require.NoError(t, err)
		require.NoError(t, gitcmd.NewCommand("fast-import").WithBareRepo(repo1).WithStdinBytes(`commit refs/test/merge
author Original <original@example.com> 0 +0000
committer Test <test@example.com> 0 +0000
data 51
fix: change title

Co-authored-by: Other <o@o.com>
from refs/heads/master
merge refs/heads/branch2
M 100644 inline README.md
data 32
# changed

Description for repo1
`).RunWithStderr(t.Context()))
		mergeID, err := git.GetFullCommitID(t.Context(), repo1, "refs/test/merge")
		require.NoError(t, err)

		post := func(token, action, commitID string, opts api.CherryPickOptions, status int) *httptest.ResponseRecorder {
			req := NewRequestWithJSON(t, "POST", "/api/v1/repos/user2/repo1/commits/"+commitID+"/"+action, &opts).AddTokenAuth(token)
			return MakeRequest(t, req, status)
		}
		resp := post(token, "cherry-pick", renamed.Commit.SHA, api.CherryPickOptions{FileOptions: api.FileOptions{NewBranchName: "own"}}, http.StatusCreated)
		assert.Equal(t, "rename\n\n(cherry picked from commit "+renamed.Commit.SHA+")\n", DecodeJSON(t, resp, &api.FileResponse{}).Commit.Message)

		opts := api.CherryPickOptions{FileOptions: api.FileOptions{BranchName: "renamed", NewBranchName: "branch2"}}
		post(token, "cherry-pick", mergeID, opts, http.StatusUnprocessableEntity)
		opts.ForcePush = true
		resp = post(token, "cherry-pick", mergeID, opts, http.StatusCreated)
		assert.Equal(t, "fix: change title\n\n(cherry picked from commit "+mergeID+")\n\nCo-authored-by: Other <o@o.com>\nCo-authored-by: Original <original@example.com>\n", DecodeJSON(t, resp, &api.FileResponse{}).Commit.Message)

		opts = api.CherryPickOptions{FileOptions: api.FileOptions{BranchName: "branch2"}, DryRun: true}
		post(token, "cherry-pick", mergeID, opts, http.StatusUnprocessableEntity)
		post(token, "revert", mergeID, opts, http.StatusNoContent)
		opts.DryRun = false
		resp = post(token, "revert", mergeID, opts, http.StatusCreated)
		assert.Equal(t, "Revert \"fix: change title\"\n\nThis reverts commit "+mergeID+".\n", DecodeJSON(t, resp, &api.FileResponse{}).Commit.Message)

		rootID := "65f1bf27bc3bf70f64657658635e66094edbcb4d"
		post(token, "revert", rootID, opts, http.StatusConflict)
		testEditorActionPostRequestError(t, session, "/user2/repo1/_cherrypick/"+rootID+"/branch2", map[string]string{"commit_choice": "direct", "revert": "true"}, "The commit conflicts with the branch in: renamed.md")

		post(token, "cherry-pick", "missing", opts, http.StatusNotFound)
		post(getUserToken(t, "user4", auth_model.AccessTokenScopeWriteRepository), "cherry-pick", mergeID, opts, http.StatusForbidden)
	})
}
