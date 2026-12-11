// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfs

import (
	"io"
	"net/http"
	"strings"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	deploykey_model "gitea.dev/models/deploykey"
	perm_model "gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}

func TestAuthenticate(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx, _ := contexttest.MockContext(t, "/")

	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

	getUserToken := func(op string, userID int64, repo *repo_model.Repository, extDoerData string) string {
		s, _ := GetLFSAuthTokenWithBearer(AuthTokenOptions{Op: op, UserID: userID, RepoID: repo.ID, UserExtDoerData: extDoerData})
		_, token, _ := strings.Cut(s, " ")
		return token
	}

	t.Run("handleLFSToken", func(t *testing.T) {
		for _, token := range []string{"", "invalid"} {
			u, _, err := handleLFSToken(ctx, token, repo1)
			require.Error(t, err)
			assert.Nil(t, u)
		}

		u, mode, err := handleLFSToken(ctx, getUserToken("download", 2, repo1, ""), repo1)
		require.NoError(t, err)
		assert.EqualValues(t, 2, u.ID)
		assert.Equal(t, perm_model.AccessModeRead, mode)
	})

	t.Run("authenticate", func(t *testing.T) {
		const prefixBearer = "Bearer "
		token := getUserToken("download", 2, repo1, "")
		assert.Equal(t, perm_model.AccessModeNone, authenticate(ctx, repo1, "", true, perm_model.AccessModeRead))
		assert.Equal(t, perm_model.AccessModeRead, authenticate(ctx, repo1, "", false, perm_model.AccessModeRead))
		restoreStrict := test.MockVariableValue(&setting.Service.RequireSignInViewStrict, true)
		assert.Equal(t, perm_model.AccessModeNone, authenticate(ctx, repo1, "", false, perm_model.AccessModeRead))
		restoreStrict()
		assert.Equal(t, perm_model.AccessModeNone, authenticate(ctx, repo1, prefixBearer+"invalid", true, perm_model.AccessModeRead))
		assert.Equal(t, perm_model.AccessModeRead, authenticate(ctx, repo1, prefixBearer+token, true, perm_model.AccessModeRead))
	})

	t.Run("handleLFSToken blocks prohibited users", func(t *testing.T) {
		user37 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 37})
		token := getUserToken("download", user37.ID, repo1, "")

		// prohibited user
		assert.True(t, user37.ProhibitLogin)
		_, _, err := handleLFSToken(ctx, token, repo1)
		assert.ErrorContains(t, err, "not allowed to access any repository")

		// normal user
		_, _ = db.GetEngine(t.Context()).ID(37).Cols("prohibit_login").Update(&user_model.User{ProhibitLogin: false})
		_, _, err = handleLFSToken(ctx, token, repo1)
		assert.NoError(t, err)

		// inactive user
		_, _ = db.GetEngine(t.Context()).ID(37).Cols("is_active").Update(&user_model.User{IsActive: false})
		_, _, err = handleLFSToken(ctx, token, repo1)
		assert.ErrorContains(t, err, "not allowed to access any repository")
	})

	t.Run("handleLFSToken blocks users without repo access", func(t *testing.T) {
		repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
		_, _, err := handleLFSToken(ctx, getUserToken("download", 10, repo2, ""), repo2)
		assert.ErrorContains(t, err, "no permission to access the repository")
	})

	t.Run("handleLFSToken requires write access for uploads", func(t *testing.T) {
		_, mode, err := handleLFSToken(ctx, getUserToken("upload", 10, repo1, ""), repo1)
		require.NoError(t, err)
		assert.Equal(t, perm_model.AccessModeRead, mode)
	})

	t.Run("handleLFSToken allows writes for authorized users", func(t *testing.T) {
		_, mode, err := handleLFSToken(ctx, getUserToken("upload", 2, repo1, ""), repo1)
		require.NoError(t, err)
		assert.GreaterOrEqual(t, mode, perm_model.AccessModeWrite)
	})

	// a deploy-key doer has no user row, so the token must carry its ext doer data to stay redeemable
	t.Run("handleLFSToken resolves deploy-key doers", func(t *testing.T) {
		key, err := deploykey_model.AddDeployKeyToken(t.Context(), repo1.ID, "lfs", perm_model.AccessModeRead)
		require.NoError(t, err)
		doer := user_model.NewDeployKeyUserWithKeyID(key.ID)

		u, mode, err := handleLFSToken(ctx, getUserToken("upload", doer.ID, repo1, doer.ExtDoerData.EncodeToString()), repo1)
		require.NoError(t, err)
		assert.Equal(t, user_model.DeployKeyUserID, u.ID)
		assert.Equal(t, perm_model.AccessModeRead, mode)
	})

	t.Run("getAuthenticatedRepository hides existence", func(t *testing.T) {
		ctx, resp := contexttest.MockContext(t, "/")
		getAuthenticatedRepository(ctx, &requestContext{User: "user2", Repo: "no-such-repo"}, false, perm_model.AccessModeWrite, auth_model.Write)
		assert.Equal(t, http.StatusUnauthorized, resp.Code)

		repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
		for _, testCase := range []struct {
			repoName      string
			authorization string
			status        int
		}{
			{repo1.Name, "", http.StatusForbidden},
			{repo2.Name, "", http.StatusNotFound},
			{repo2.Name, "Bearer " + getUserToken("download", 2, repo2, ""), http.StatusForbidden},
		} {
			ctx, resp := contexttest.MockContext(t, "/")
			contexttest.LoadUser(t, ctx, 4)
			rc := &requestContext{User: "user2", Repo: testCase.repoName, Authorization: testCase.authorization}
			assert.Nil(t, getAuthenticatedRepository(ctx, rc, true, perm_model.AccessModeWrite, auth_model.Write))
			assert.Equal(t, testCase.status, resp.Code)
		}
	})
}

func TestBatchHandlerBodyLimit(t *testing.T) {
	ctx, resp := contexttest.MockContext(t, "POST /")
	ctx.Req.Body = io.NopCloser(strings.NewReader(strings.Repeat(" ", 2*maxJSONBodySize)))
	BatchHandler(ctx)
	assert.Equal(t, http.StatusRequestEntityTooLarge, resp.Code)
}

func TestVerifyLockHandler(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	for body, wantStatus := range map[string]int{"": http.StatusOK, "{": http.StatusBadRequest} {
		ctx, resp := contexttest.MockContext(t, "POST /")
		ctx.SetPathParam("username", "user2")
		ctx.SetPathParam("reponame", "repo1")
		contexttest.LoadUser(t, ctx, 2)
		ctx.Req.Body = io.NopCloser(strings.NewReader(body))
		ctx.Req.ContentLength = -1
		VerifyLockHandler(ctx)
		assert.Equal(t, wantStatus, resp.Code)
	}
}
