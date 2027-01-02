// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfs

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	auth_model "gitea.dev/models/auth"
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
	"gitea.dev/modules/timeutil"
	"gitea.dev/services/context"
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
		assert.False(t, authenticate(ctx, repo1, "", true, perm_model.AccessModeRead))
		assert.True(t, authenticate(ctx, repo1, "", false, perm_model.AccessModeRead))
		restoreStrict := test.MockVariableValue(&setting.Service.RequireSignInViewStrict, true)
		assert.False(t, authenticate(ctx, repo1, "", false, perm_model.AccessModeRead))
		restoreStrict()
		assert.False(t, authenticate(ctx, repo1, prefixBearer+"invalid", true, perm_model.AccessModeRead))
		assert.True(t, authenticate(ctx, repo1, prefixBearer+token, true, perm_model.AccessModeRead))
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
		key, err := deploykey_model.AddDeployKey(t.Context(), &deploykey_model.DeployKey{RepoID: repo1.ID, KeyType: deploykey_model.KeyTypeToken, Name: "lfs", Mode: perm_model.AccessModeRead, ExpiresUnix: timeutil.TimeStampNow().Add(60)}, "")
		require.NoError(t, err)
		doer := user_model.NewDeployKeyUserWithKeyID(key.ID)

		downloadToken := getUserToken("download", doer.ID, repo1, doer.ExtDoerData.EncodeToString())
		u, err := handleLFSToken(ctx, downloadToken, repo1, perm_model.AccessModeRead)
		require.NoError(t, err)
		assert.Equal(t, user_model.DeployKeyUserID, u.ID)

		_, err = handleLFSToken(ctx, getUserToken("upload", doer.ID, repo1, doer.ExtDoerData.EncodeToString()), repo1, perm_model.AccessModeWrite)
		assert.ErrorContains(t, err, "no permission to access the repository")

		defer timeutil.MockSet(key.ExpiresUnix.AsTime())()
		_, err = handleLFSToken(ctx, downloadToken, repo1, perm_model.AccessModeRead)
		assert.ErrorContains(t, err, "no permission to access the repository")
	})

	t.Run("getAuthenticatedRepository answers a hidden repository like a missing one", func(t *testing.T) {
		repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2, IsPrivate: true})
		require.NoError(t, repo_model.NewRedirect(t.Context(), repo2.OwnerID, repo2.ID, "oldrepo2", repo2.Name))
		request := func(doer *user_model.User, repoName string, accessMode perm_model.AccessMode) *httptest.ResponseRecorder {
			ctx, resp := contexttest.MockContext(t, "/")
			ctx.Doer, ctx.IsSigned = doer, doer != nil
			rc := &requestContext{User: "user2", Repo: repoName}
			assert.Nil(t, getAuthenticatedRepository(ctx, rc, false, accessMode, auth_model.GetScopeLevelFromAccessMode(accessMode)))
			return resp
		}
		assertSameAnswer := func(doer *user_model.User, accessMode perm_model.AccessMode, status int) {
			missing := request(doer, "no-such-repo", accessMode)
			for _, name := range []string{repo2.Name, "oldrepo2"} {
				hidden := request(doer, name, accessMode)
				assert.Equal(t, status, hidden.Code)
				assert.Equal(t, missing.Code, hidden.Code)
				assert.Equal(t, missing.Header(), hidden.Header())
				assert.Equal(t, missing.Body.String(), hidden.Body.String())
			}
		}

		user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
		// the owner of repo2, but the token has no repository scope
		user2NoRepoScope := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		user2NoRepoScope.ExtDoerData = user_model.NewTokenExtDoerData(user_model.CredentialAccessToken, 1, auth_model.AccessTokenScopeReadUser)
		for _, accessMode := range []perm_model.AccessMode{perm_model.AccessModeRead, perm_model.AccessModeWrite} {
			assertSameAnswer(nil, accessMode, http.StatusUnauthorized)
			assertSameAnswer(user4, accessMode, http.StatusNotFound)
			assertSameAnswer(user2NoRepoScope, accessMode, http.StatusForbidden)
		}
		assert.Equal(t, `Basic realm="gitea-lfs"`, request(nil, repo2.Name, perm_model.AccessModeRead).Header().Get("WWW-Authenticate"))

		// a reader is told that write access is missing
		assert.Equal(t, http.StatusForbidden, request(user4, repo1.Name, perm_model.AccessModeWrite).Code)
	})

	t.Run("getAuthenticatedRepository finds a renamed repository", func(t *testing.T) {
		user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		for _, rc := range []*requestContext{
			{User: "user2", Repo: "oldrepo1"},
			{User: "olduser2", Repo: "repo1"},
			{User: "olduser2", Repo: "oldrepo1"},
		} {
			ctx, resp := contexttest.MockContext(t, "/")
			ctx.Doer, ctx.IsSigned = user2, true
			repo := getAuthenticatedRepository(ctx, rc, true, perm_model.AccessModeWrite, auth_model.Write)
			if assert.NotNil(t, repo, "%s/%s: %d", rc.User, rc.Repo, resp.Code) {
				assert.Equal(t, repo1.ID, repo.ID)
			}
		}
	})
}

func TestBatchHandlerBodyLimit(t *testing.T) {
	check := func(body string, wantStatus int) {
		t.Helper()
		ctx, resp := contexttest.MockContext(t, "POST /")
		ctx.Req.Body = io.NopCloser(strings.NewReader(body))
		BatchHandler(ctx)
		assert.Equal(t, wantStatus, resp.Code)
	}
	check(`{`, http.StatusBadRequest)
	check(strings.Repeat(" ", 1024*1024)+`{}`, http.StatusRequestEntityTooLarge)
}

func TestLockPaging(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.LFS.LocksPagingNum, 2)()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	owner := repo.MustOwner(t.Context())
	var locks git_model.LFSLockList
	for _, path := range []string{"a", "b", "c", "d"} {
		lock, err := git_model.CreateLFSLock(t.Context(), repo, &git_model.LFSLock{OwnerID: owner.ID, Path: path})
		require.NoError(t, err)
		locks = append(locks, lock)
	}

	request := func(url string) (*context.Context, *httptest.ResponseRecorder) {
		ctx, resp := contexttest.MockContext(t, url)
		ctx.SetPathParam("username", owner.Name)
		ctx.SetPathParam("reponame", repo.Name)
		ctx.Doer, ctx.IsSigned = owner, true
		return ctx, resp
	}
	verify := func(body string, wantStatus int) api.LFSLockListVerify {
		t.Helper()
		ctx, resp := request("POST /?cursor=2&limit=1")
		ctx.Req.Body = io.NopCloser(strings.NewReader(body))
		VerifyLockHandler(ctx)
		require.Equal(t, wantStatus, resp.Code, body)

		var list api.LFSLockListVerify
		if resp.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &list))
		}
		return list
	}

	verify("", http.StatusBadRequest)
	verify(`{`, http.StatusBadRequest)

	first := verify(`{}`, http.StatusOK)
	require.Len(t, first.Ours, 2)
	assert.Equal(t, "a", first.Ours[0].Path)
	assert.Equal(t, "b", first.Ours[1].Path)
	require.Equal(t, first.Ours[1].ID, first.Next)

	limited := verify(`{"limit":1}`, http.StatusOK)
	assert.Equal(t, first.Ours[:1], limited.Ours)
	assert.Equal(t, first.Ours[0].ID, limited.Next)

	ctx, resp := request("GET /?cursor=" + limited.Next)
	GetListLockHandler(ctx)
	require.Equal(t, http.StatusOK, resp.Code)
	var list api.LFSLockList
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &list))
	require.Len(t, list.Locks, 2)
	assert.Equal(t, "b", list.Locks[0].Path)
	assert.Equal(t, "c", list.Locks[1].Path)
	assert.Equal(t, list.Locks[1].ID, list.Next)

	_, err := git_model.DeleteLFSLockByID(t.Context(), locks[0].ID, repo, owner, false)
	require.NoError(t, err)
	last := verify(`{"cursor":"`+first.Next+`"}`, http.StatusOK)
	require.Len(t, last.Ours, 2)
	assert.Equal(t, "c", last.Ours[0].Path)
	assert.Equal(t, "d", last.Ours[1].Path)
	assert.Empty(t, last.Next)
}
