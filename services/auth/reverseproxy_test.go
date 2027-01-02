// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"net/http"
	"testing"

	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/session"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReverseProxyIgnoresBot(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.ReverseProxyAuthUser, "X-WEBAUTH-USER")()
	defer test.MockVariableValue(&setting.ReverseProxyAuthEmail, "X-WEBAUTH-EMAIL")()
	defer test.MockVariableValue(&setting.Service.EnableReverseProxyEmail, true)()
	require.NoError(t, user_model.UpdateUserCols(t.Context(), &user_model.User{ID: 2, Type: user_model.UserTypeBot}, "type"))

	req, err := http.NewRequest(http.MethodGet, "/", nil)
	require.NoError(t, err)
	req.Header.Set(setting.ReverseProxyAuthUser, "user2")
	req.Header.Set(setting.ReverseProxyAuthEmail, "user2@example.com")
	user, err := (&ReverseProxy{}).Verify(req, nil, nil, nil)
	require.NoError(t, err)
	assert.Nil(t, user)
}

type releaseCountingStore struct {
	session.Store
	released int
}

func (s *releaseCountingStore) Release() error {
	s.released++
	return s.Store.Release()
}

func TestReverseProxyLastLogin(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.ReverseProxyAuthUser, "X-WEBAUTH-USER")()

	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	require.Zero(t, user.LastLoginUnix)

	sess := &releaseCountingStore{Store: session.NewMockMemStore("reverse-proxy-last-login")}
	ctx, resp := contexttest.MockContext(t, "/", contexttest.MockContextOption{SessionStore: sess})
	ctx.Req.Header.Set(setting.ReverseProxyAuthUser, user.Name)
	rp := &ReverseProxy{CreateSession: true}

	_, err := rp.Verify(ctx.Req, resp, ctx, ctx.Session)
	require.NoError(t, err)
	assert.NotZero(t, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: user.ID}).LastLoginUnix)
	assert.Equal(t, 1, sess.released)

	user.LastLoginUnix = 1
	require.NoError(t, user_model.UpdateUserCols(t.Context(), user, "last_login_unix"))

	_, err = rp.Verify(ctx.Req, resp, ctx, ctx.Session)
	require.NoError(t, err)
	assert.EqualValues(t, 1, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: user.ID}).LastLoginUnix) // no write without a new session
	assert.Equal(t, 1, sess.released)
}

func TestReverseProxyEmailAsUserName(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.ReverseProxyAuthUser, "X-Auth-Request-Email")()
	defer test.MockVariableValue(&setting.Service.EnableReverseProxyAutoRegister, true)()

	verify := func(t *testing.T, value string) (*user_model.User, error) {
		ctx, resp := contexttest.MockContext(t, "/")
		ctx.Req.Header.Set(setting.ReverseProxyAuthUser, value)
		return (&ReverseProxy{}).Verify(ctx.Req, resp, ctx, nil)
	}

	t.Run("ExistingUser", func(t *testing.T) {
		user, err := verify(t, "user2@example.com")
		require.NoError(t, err)
		require.NotNil(t, user)
		assert.EqualValues(t, 2, user.ID)
	})

	t.Run("AutoRegister", func(t *testing.T) {
		unittest.AssertNotExistsBean(t, &user_model.User{LowerName: "new.proxy-user"})
		user, err := verify(t, "New.Proxy-User@example.org")
		require.NoError(t, err)
		require.NotNil(t, user)
		assert.Equal(t, "New.Proxy-User", user.Name)
		assert.Equal(t, "New.Proxy-User@example.org", user.Email)

		// the next request must resolve to the same user instead of trying to register again
		again, err := verify(t, "new.proxy-user@example.org")
		require.NoError(t, err)
		require.NotNil(t, again)
		assert.Equal(t, user.ID, again.ID)
	})

	t.Run("NameTakenByOtherUser", func(t *testing.T) {
		// "user2" already exists with another email, it must not be matched by the derived name
		user, err := verify(t, "user2@other.example.org")
		require.NoError(t, err)
		assert.Nil(t, user)
	})
}
