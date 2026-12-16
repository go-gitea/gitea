// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfs

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"gitea.dev/models/db"
	deploykey_model "gitea.dev/models/deploykey"
	git_model "gitea.dev/models/git"
	perm_model "gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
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
			u, err := handleLFSToken(ctx, token, repo1, perm_model.AccessModeRead)
			require.Error(t, err)
			assert.Nil(t, u)
		}

		u, err := handleLFSToken(ctx, getUserToken("download", 2, repo1, ""), repo1, perm_model.AccessModeRead)
		require.NoError(t, err)
		assert.EqualValues(t, 2, u.ID)
	})

	t.Run("authenticate", func(t *testing.T) {
		const prefixBearer = "Bearer "
		token := getUserToken("download", 2, repo1, "")
		assert.False(t, authenticate(ctx, repo1, "", true, false))
		assert.True(t, authenticate(ctx, repo1, "", false, false))
		restoreStrict := test.MockVariableValue(&setting.Service.RequireSignInViewStrict, true)
		assert.False(t, authenticate(ctx, repo1, "", false, false))
		restoreStrict()
		assert.False(t, authenticate(ctx, repo1, prefixBearer+"invalid", true, false))
		assert.True(t, authenticate(ctx, repo1, prefixBearer+token, true, false))
	})

	handleLFSTokenTestPerm := func(op string, userID int64, repo *repo_model.Repository, accessMode perm_model.AccessMode) error {
		u, err := handleLFSToken(ctx, getUserToken(op, userID, repo, ""), repo, accessMode)
		if err == nil {
			assert.Equal(t, userID, u.ID)
		}
		return err
	}

	t.Run("handleLFSToken blocks prohibited users", func(t *testing.T) {
		user37 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 37})

		// prohibited user
		assert.True(t, user37.ProhibitLogin)
		err := handleLFSTokenTestPerm("download", 37, repo1, perm_model.AccessModeRead)
		assert.ErrorContains(t, err, "not allowed to access any repository")

		// normal user
		_, _ = db.GetEngine(t.Context()).ID(37).Cols("prohibit_login").Update(&user_model.User{ProhibitLogin: false})
		err = handleLFSTokenTestPerm("download", 37, repo1, perm_model.AccessModeRead)
		assert.NoError(t, err)

		// inactive user
		_, _ = db.GetEngine(t.Context()).ID(37).Cols("is_active").Update(&user_model.User{IsActive: false})
		err = handleLFSTokenTestPerm("download", 37, repo1, perm_model.AccessModeRead)
		assert.ErrorContains(t, err, "not allowed to access any repository")
	})

	t.Run("handleLFSToken blocks users without repo access", func(t *testing.T) {
		repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
		err := handleLFSTokenTestPerm("download", 10, repo2, perm_model.AccessModeRead)
		assert.ErrorContains(t, err, "no permission to access the repository")
	})

	t.Run("handleLFSToken requires write access for uploads", func(t *testing.T) {
		err := handleLFSTokenTestPerm("download", 10, repo1, perm_model.AccessModeRead)
		assert.NoError(t, err)
		err = handleLFSTokenTestPerm("upload", 10, repo1, perm_model.AccessModeWrite)
		assert.ErrorContains(t, err, "no permission to access the repository")
	})

	t.Run("handleLFSToken allows writes for authorized users", func(t *testing.T) {
		err := handleLFSTokenTestPerm("upload", 2, repo1, perm_model.AccessModeWrite)
		assert.NoError(t, err)
	})

	// a deploy-key doer has no user row, so the token must carry its ext doer data to stay redeemable
	t.Run("handleLFSToken resolves deploy-key doers", func(t *testing.T) {
		key, err := deploykey_model.AddDeployKeyToken(t.Context(), repo1.ID, "lfs", perm_model.AccessModeRead)
		require.NoError(t, err)
		doer := user_model.NewDeployKeyUserWithKeyID(key.ID)

		u, err := handleLFSToken(ctx, getUserToken("download", doer.ID, repo1, doer.ExtDoerData.EncodeToString()), repo1, perm_model.AccessModeRead)
		require.NoError(t, err)
		assert.Equal(t, user_model.DeployKeyUserID, u.ID)

		_, err = handleLFSToken(ctx, getUserToken("upload", doer.ID, repo1, doer.ExtDoerData.EncodeToString()), repo1, perm_model.AccessModeWrite)
		assert.ErrorContains(t, err, "no permission to access the repository")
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
	defer test.MockVariableValue(&setting.LFS.LocksPagingNum, 2)()
	for _, path := range []string{"a", "b", "c"} {
		_, err := git_model.CreateLFSLock(t.Context(), &repo_model.Repository{ID: 1}, &git_model.LFSLock{OwnerID: 2, Path: path})
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		body       string
		wantStatus int
		wantPaths  []string
		wantNext   string
	}{
		{`{}`, http.StatusOK, []string{"a", "b"}, "2"},
		{`{"cursor":"2"}`, http.StatusOK, []string{"c"}, ""},
		{`{"limit":1}`, http.StatusOK, []string{"a"}, "2"},
		{`{`, http.StatusBadRequest, nil, ""},
	} {
		ctx, resp := contexttest.MockContext(t, "POST /")
		ctx.SetPathParam("username", "user2")
		ctx.SetPathParam("reponame", "repo1")
		contexttest.LoadUser(t, ctx, 2)
		ctx.Req.Body = io.NopCloser(strings.NewReader(tc.body))
		VerifyLockHandler(ctx)
		assert.Equal(t, tc.wantStatus, resp.Code, tc.body)

		var list api.LFSLockListVerify
		require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &list))
		var paths []string
		for _, lock := range list.Ours {
			paths = append(paths, lock.Path)
		}
		assert.Equal(t, tc.wantPaths, paths, tc.body)
		assert.Equal(t, tc.wantNext, list.Next, tc.body)
	}
}
