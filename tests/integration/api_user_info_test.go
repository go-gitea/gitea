// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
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

	t.Run("HiddenOrganization", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()

		// user2 is no member of the private organization privated_org
		token := getUserToken(t, "user2", auth_model.AccessTokenScopeReadUser, auth_model.AccessTokenScopeReadOrganization)
		for _, path := range []string{"/api/v1/users/%s", "/api/v1/orgs/%s", "/api/v1/orgs/%s/public_members", "/api/v1/users/user2/orgs/%s/permissions"} {
			hidden := MakeRequest(t, NewRequestf(t, "GET", path, "privated_org").AddTokenAuth(token), http.StatusNotFound).Body.String()
			missing := MakeRequest(t, NewRequestf(t, "GET", path, "no-such-org").AddTokenAuth(token), http.StatusNotFound).Body.String()
			assert.Equal(t, missing, hidden, path)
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
