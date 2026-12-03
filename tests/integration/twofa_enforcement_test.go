// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/services/auth/source/ldap"
	"gitea.dev/services/auth/source/oauth2"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTwoFactorAuthEnforcementLoginSourceSkip(t *testing.T) {
	defer test.MockVariableValue(&setting.TwoFactorAuthEnforced, true)()

	setupUser := func(t *testing.T, useLDAP bool, twoFactorPolicy string) string {
		t.Helper()
		if useLDAP {
			source := &auth_model.Source{
				Type:            auth_model.LDAP,
				Name:            "test-2fa-enforcement",
				IsActive:        true,
				TwoFactorPolicy: twoFactorPolicy,
				Cfg:             &ldap.Source{},
			}
			require.NoError(t, auth_model.CreateSource(t.Context(), source))

			user2 := &user_model.User{ID: 2, LoginType: auth_model.LDAP, LoginSource: source.ID}
			require.NoError(t, user_model.UpdateUserCols(t.Context(), user2, "login_type", "login_source"))
		}

		token := &auth_model.AccessToken{UID: 2, Name: "test-2fa-enforcement", Scope: auth_model.AccessTokenScopeReadRepository}
		require.NoError(t, auth_model.NewAccessToken(t.Context(), token))
		return token.Token
	}

	testRepoAccess := func(t *testing.T, useLDAP bool, twoFactorPolicy string, expectedStatus int) {
		t.Helper()
		defer tests.PrepareTestEnv(t)()
		token := setupUser(t, useLDAP, twoFactorPolicy)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user2/repo1").AddTokenAuth(token), expectedStatus)
	}

	t.Run("LDAPSourceWithSkip", func(t *testing.T) {
		testRepoAccess(t, true, "skip", http.StatusOK)
	})

	t.Run("LDAPSourceWithoutSkip", func(t *testing.T) {
		testRepoAccess(t, true, "", http.StatusNotFound)
	})

	t.Run("LocalUser", func(t *testing.T) {
		testRepoAccess(t, false, "", http.StatusNotFound)
	})
}

func TestTwoFactorAuthEnforcementWebLoginSourceSkip(t *testing.T) {
	defer test.MockVariableValue(&setting.TwoFactorAuthEnforced, true)()
	defer tests.PrepareTestEnv(t)()

	session := loginUser(t, "user2")
	source := &auth_model.Source{
		Type:            auth_model.LDAP,
		Name:            "test-2fa-enforcement-web",
		IsActive:        true,
		TwoFactorPolicy: "skip",
		Cfg:             &ldap.Source{},
	}
	require.NoError(t, auth_model.CreateSource(t.Context(), source))
	user2 := &user_model.User{ID: 2, LoginType: auth_model.LDAP, LoginSource: source.ID}
	require.NoError(t, user_model.UpdateUserCols(t.Context(), user2, "login_type", "login_source"))

	session.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1"), http.StatusOK)
	resp := session.MakeRequest(t, NewRequest(t, "GET", "/"), http.StatusOK)
	assert.NotContains(t, resp.Body.String(), "You must set up two-factor authentication")
}

func TestTwoFactorAuthEnforcementOAuthPasswordSignIn(t *testing.T) {
	defer test.MockVariableValue(&setting.TwoFactorAuthEnforced, true)()
	defer tests.PrepareTestEnv(t)()

	source := &auth_model.Source{
		Type:            auth_model.OAuth2,
		Name:            "test-2fa-enforcement-oauth-password",
		IsActive:        true,
		TwoFactorPolicy: "skip",
		Cfg:             &oauth2.Source{Provider: "gitea"},
	}
	require.NoError(t, auth_model.CreateSource(t.Context(), source))
	user2 := &user_model.User{ID: 2, LoginType: auth_model.OAuth2, LoginSource: source.ID}
	require.NoError(t, user_model.UpdateUserCols(t.Context(), user2, "login_type", "login_source"))

	session := loginUser(t, "user2")
	session.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1"), http.StatusNotFound)
	resp := session.MakeRequest(t, NewRequest(t, "GET", "/"), http.StatusOK)
	assert.Contains(t, resp.Body.String(), "You must set up two-factor authentication")
}

func TestTwoFactorAuthEnforcementOAuthSignInSkip(t *testing.T) {
	defer test.MockVariableValue(&setting.TwoFactorAuthEnforced, true)()
	defer tests.PrepareTestEnv(t)()

	const sourceName = "test-2fa-enforcement-oauth-signin"
	srv := newFakeOIDCServer(t, FakeOIDCConfig{Sub: "oauth-enforcement-sub", Email: "user2@example.com"})
	require.NoError(t, auth_model.CreateSource(t.Context(), &auth_model.Source{
		Type:            auth_model.OAuth2,
		Name:            sourceName,
		IsActive:        true,
		TwoFactorPolicy: "skip",
		Cfg: &oauth2.Source{
			Provider:                      "openidConnect",
			ClientID:                      "test-client-id",
			ClientSecret:                  "test-client-secret",
			OpenIDConnectAutoDiscoveryURL: srv.URL + "/.well-known/openid-configuration",
		},
	}))
	source := unittest.AssertExistsAndLoadBean(t, &auth_model.Source{Name: sourceName})
	user2 := &user_model.User{ID: 2, LoginType: auth_model.OAuth2, LoginSource: source.ID, LoginName: "oauth-enforcement-sub"}
	require.NoError(t, user_model.UpdateUserCols(t.Context(), user2, "login_type", "login_source", "login_name"))

	session := emptyTestSession(t)
	resp := session.MakeRequest(t, NewRequest(t, "GET", "/user/oauth2/"+sourceName), http.StatusTemporaryRedirect)
	u, err := url.Parse(resp.Header().Get("Location"))
	require.NoError(t, err)
	callbackURL := fmt.Sprintf("/user/oauth2/%s/callback?code=test-code&state=%s", sourceName, url.QueryEscape(u.Query().Get("state")))
	session.MakeRequest(t, NewRequest(t, "GET", callbackURL), http.StatusSeeOther)

	session.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1"), http.StatusOK)
	resp = session.MakeRequest(t, NewRequest(t, "GET", "/"), http.StatusOK)
	assert.NotContains(t, resp.Body.String(), "You must set up two-factor authentication")
}
