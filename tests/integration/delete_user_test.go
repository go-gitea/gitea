// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"

	auth_model "gitea.dev/models/auth"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/test"
	"gitea.dev/modules/translation"
	"gitea.dev/services/auth/source/oauth2"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func assertUserDeleted(t *testing.T, userID int64) {
	unittest.AssertNotExistsBean(t, &user_model.User{ID: userID})
	unittest.AssertNotExistsBean(t, &user_model.Follow{UserID: userID})
	unittest.AssertNotExistsBean(t, &user_model.Follow{FollowID: userID})
	unittest.AssertNotExistsBean(t, &repo_model.Repository{OwnerID: userID})
	unittest.AssertNotExistsBean(t, &access_model.Access{UserID: userID})
	unittest.AssertNotExistsBean(t, &organization.OrgUser{UID: userID})
	unittest.AssertNotExistsBean(t, &issues_model.IssueUser{UID: userID})
	unittest.AssertNotExistsBean(t, &organization.TeamUser{UID: userID})
	unittest.AssertNotExistsBean(t, &repo_model.Star{UID: userID})
}

func TestUserDeleteAccount(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	t.Run("StillOwnRepos", func(t *testing.T) {
		session := loginUser(t, "user2")
		urlStr := "/user/settings/account/delete?password=" + userPassword
		req := NewRequest(t, "POST", urlStr)
		resp := session.MakeRequest(t, req, http.StatusBadRequest)
		assert.NotEmpty(t, test.ParseJSONError(resp.Body.Bytes()).ErrorMessage)
		// user should not have been deleted, because the user still owns repos
		unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	})

	t.Run("InactiveAuthSource", func(t *testing.T) {
		session := loginUser(t, "user2")
		source := &auth_model.Source{Type: auth_model.OAuth2, Name: "test-inactive", Cfg: &oauth2.Source{}}
		require.NoError(t, auth_model.CreateSource(t.Context(), source))
		require.NoError(t, user_model.UpdateUserCols(t.Context(), &user_model.User{ID: 2, LoginType: source.Type, LoginSource: source.ID}, "login_type", "login_source"))

		req := NewRequest(t, "POST", "/user/settings/account/delete?password="+userPassword)
		resp := session.MakeRequest(t, req, http.StatusBadRequest)
		assert.Equal(t, translation.NewLocale("en-US").TrString("form.unsupported_login_type"), test.ParseJSONError(resp.Body.Bytes()).ErrorMessage)
	})

	t.Run("Delete", func(t *testing.T) {
		session := loginUser(t, "user8")
		urlStr := "/user/settings/account/delete?password=" + userPassword
		req := NewRequest(t, "POST", urlStr)
		resp := session.MakeRequest(t, req, http.StatusOK)
		assert.NotEmpty(t, test.ParseJSONRedirect(resp.Body.Bytes()).Redirect)

		assertUserDeleted(t, 8)
		unittest.CheckConsistencyFor(t, &user_model.User{})
	})
}
