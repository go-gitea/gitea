// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIUserInfo(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	user := "user1"
	user2 := "user31"

	org3 := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "org3"})

	session := loginUser(t, user)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadUser)

	t.Run("GetInfo", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()

		req := NewRequest(t, "GET", "/api/v1/users/"+user2).
			AddTokenAuth(token)
		resp := MakeRequest(t, req, http.StatusOK)

		u := DecodeJSON(t, resp, &api.User{})
		assert.Equal(t, user2, u.UserName)

		req = NewRequest(t, "GET", "/api/v1/users/"+user2)
		MakeRequest(t, req, http.StatusNotFound)

		// test if the placaholder Mail is returned if a User is not logged in
		req = NewRequest(t, "GET", "/api/v1/users/"+org3.Name)
		resp = MakeRequest(t, req, http.StatusOK)
		u = DecodeJSON(t, resp, &api.User{})
		assert.Equal(t, org3.GetPlaceholderEmail(), u.Email)

		// Test if the correct Mail is returned if a User is logged in
		req = NewRequest(t, "GET", "/api/v1/users/"+org3.Name).
			AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)
		u = DecodeJSON(t, resp, &api.User{})
		assert.Equal(t, org3.GetEmail(), u.Email)
	})

	t.Run("HiddenOrganizationAndBot", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()

		// user2 is no member of the private organization privated_org and can't see the private bot user31
		_, err := db.GetEngine(t.Context()).ID(31).Cols("type").Update(&user_model.User{Type: user_model.UserTypeBot})
		require.NoError(t, err)
		token := getUserToken(t, "user2", auth_model.AccessTokenScopeReadUser, auth_model.AccessTokenScopeReadOrganization, auth_model.AccessTokenScopeReadRepository, auth_model.AccessTokenScopeReadPackage)
		for _, path := range []string{
			"/api/v1/users/%s", "/api/v1/users/%s/repos", "/api/v1/users/%s/followers", "/api/v1/users/user2/orgs/%s/permissions", "/api/v1/packages/%s",
			"/api/v1/orgs/%s", "/api/v1/orgs/%s/repos", "/api/v1/orgs/%s/teams", "/api/v1/orgs/%s/hooks", "/api/v1/orgs/%s/public_members",
		} {
			missing := MakeRequest(t, NewRequestf(t, "GET", path, "no-such-owner").AddTokenAuth(token), http.StatusNotFound).Body.String()
			for _, name := range []string{"privated_org", "user31"} {
				hidden := MakeRequest(t, NewRequestf(t, "GET", path, name).AddTokenAuth(token), http.StatusNotFound).Body.String()
				assert.Equal(t, missing, hidden, "%s %s", path, name)
			}
		}
	})

	t.Run("GetAuthenticatedUser", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()

		req := NewRequest(t, "GET", "/api/v1/user").
			AddTokenAuth(token)
		resp := MakeRequest(t, req, http.StatusOK)

		u := DecodeJSON(t, resp, &api.User{})
		assert.Equal(t, user, u.UserName)
	})
}
