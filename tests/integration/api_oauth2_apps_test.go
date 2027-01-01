// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOAuth2Application(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	testAPICreateOAuth2Application(t)
	testAPIListOAuth2Applications(t)
	testAPIGetOAuth2Application(t)
	testAPIUpdateOAuth2Application(t)
	testAPIDeleteOAuth2Application(t)
}

func testAPICreateOAuth2Application(t *testing.T) {
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	redirectURIs := []string{"http://www.google.com", "my-app:foo"}
	appBody := api.CreateOAuth2ApplicationOptions{Name: "test-app-1", RedirectURIs: redirectURIs, ConfidentialClient: true}

	// no custom scheme
	req := NewRequestWithJSON(t, "POST", "/api/v1/user/applications/oauth2", &appBody).AddBasicAuth(user.Name)
	MakeRequest(t, req, http.StatusBadRequest)

	// with custom scheme
	defer test.MockVariableValue(&setting.OAuth2.CustomSchemes, []string{"my-app"})()
	req = NewRequestWithJSON(t, "POST", "/api/v1/user/applications/oauth2", &appBody).AddBasicAuth(user.Name)
	resp := MakeRequest(t, req, http.StatusCreated)
	createdApp := DecodeJSON(t, resp, &api.OAuth2Application{})

	assert.Equal(t, appBody.Name, createdApp.Name)
	assert.Len(t, createdApp.ClientSecret, 56)
	assert.Len(t, createdApp.ClientID, 36)
	assert.True(t, createdApp.ConfidentialClient)
	assert.NotEmpty(t, createdApp.Created)
	assert.Equal(t, redirectURIs, createdApp.RedirectURIs)
	unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{UID: user.ID, Name: createdApp.Name})
}

func testAPIListOAuth2Applications(t *testing.T) {
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	session := loginUser(t, user.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadUser)

	existApp := unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{UID: user.ID, Name: "test-app-1", ConfidentialClient: true})
	require.NotEmpty(t, existApp.RedirectURIs)

	req := NewRequest(t, "GET", "/api/v1/user/applications/oauth2").AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusOK)

	appList := DecodeJSON(t, resp, api.OAuth2ApplicationList{})
	expectedApp := appList[0]

	assert.Equal(t, expectedApp.Name, existApp.Name)
	assert.Equal(t, expectedApp.ClientID, existApp.ClientID)
	assert.Equal(t, expectedApp.ConfidentialClient, existApp.ConfidentialClient)
	assert.Len(t, expectedApp.ClientID, 36)
	assert.Empty(t, expectedApp.ClientSecret)
	assert.Equal(t, expectedApp.RedirectURIs, existApp.RedirectURIs)
	unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{ID: expectedApp.ID, Name: expectedApp.Name})
}

func testAPIDeleteOAuth2Application(t *testing.T) {
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	session := loginUser(t, user.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteUser)

	oldApp := unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{UID: user.ID, Name: "test-app-1"})

	urlStr := fmt.Sprintf("/api/v1/user/applications/oauth2/%d", oldApp.ID)
	req := NewRequest(t, "DELETE", urlStr).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusNoContent)

	unittest.AssertNotExistsBean(t, &auth_model.OAuth2Application{UID: oldApp.UID, Name: oldApp.Name})

	// Delete again will return not found
	req = NewRequest(t, "DELETE", urlStr).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusNotFound)
}

func testAPIGetOAuth2Application(t *testing.T) {
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	session := loginUser(t, user.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadUser)

	existApp := unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{UID: user.ID, Name: "test-app-1", ConfidentialClient: true})
	require.NotEmpty(t, existApp.RedirectURIs)

	req := NewRequest(t, "GET", fmt.Sprintf("/api/v1/user/applications/oauth2/%d", existApp.ID)).AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusOK)
	expectedApp := DecodeJSON(t, resp, &api.OAuth2Application{})

	assert.Equal(t, expectedApp.Name, existApp.Name)
	assert.Equal(t, expectedApp.ClientID, existApp.ClientID)
	assert.Equal(t, expectedApp.ConfidentialClient, existApp.ConfidentialClient)
	assert.Len(t, expectedApp.ClientID, 36)
	assert.Empty(t, expectedApp.ClientSecret)
	assert.Equal(t, expectedApp.RedirectURIs, existApp.RedirectURIs)
	unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{ID: expectedApp.ID, Name: expectedApp.Name})
}

func testAPIUpdateOAuth2Application(t *testing.T) {
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})

	existApp := unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{UID: user.ID, Name: "test-app-1"})
	redirectURIs := []string{"https://www.google.com", "my-app:foo"}
	appBody := api.CreateOAuth2ApplicationOptions{Name: "test-app-1", RedirectURIs: redirectURIs, ConfidentialClient: true}
	urlStr := fmt.Sprintf("/api/v1/user/applications/oauth2/%d", existApp.ID)

	// no custom scheme
	req := NewRequestWithJSON(t, "PATCH", urlStr, &appBody).AddBasicAuth(user.Name)
	MakeRequest(t, req, http.StatusBadRequest)

	// with custom scheme
	defer test.MockVariableValue(&setting.OAuth2.CustomSchemes, []string{"my-app"})()
	req = NewRequestWithJSON(t, "PATCH", urlStr, &appBody).AddBasicAuth(user.Name)
	resp := MakeRequest(t, req, http.StatusOK)

	expectedApp := DecodeJSON(t, resp, &api.OAuth2Application{})
	assert.Equal(t, expectedApp.RedirectURIs, appBody.RedirectURIs)
	assert.Equal(t, expectedApp.ConfidentialClient, appBody.ConfidentialClient)
	unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{ID: expectedApp.ID, Name: expectedApp.Name})
}

func TestAPIOwnerOAuth2Applications(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	const adminURL, orgURL, userURL = "/api/v1/admin/applications/oauth2", "/api/v1/orgs/org3/applications/oauth2", "/api/v1/user/applications/oauth2"
	adminToken := getUserToken(t, "user1", auth_model.AccessTokenScopeAll)
	ownerToken := getUserToken(t, "user2", auth_model.AccessTokenScopeAll)
	body := &api.CreateOAuth2ApplicationOptions{Name: "test-app", RedirectURIs: []string{"https://example.com"}, ConfidentialClient: true}

	testCRUD := func(t *testing.T, baseURL, token string, ownerID int64, otherURLs ...string) {
		resp := MakeRequest(t, NewRequestWithJSON(t, "POST", baseURL, body).AddTokenAuth(token), http.StatusCreated)
		created := DecodeJSON(t, resp, &api.OAuth2Application{})
		app := unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{ID: created.ID})
		assert.Equal(t, ownerID, app.UID)
		assert.True(t, app.ValidateClientSecret([]byte(created.ClientSecret)))

		resp = MakeRequest(t, NewRequest(t, "GET", baseURL).AddTokenAuth(token), http.StatusOK)
		apps := DecodeJSON(t, resp, api.OAuth2ApplicationList{})
		assert.Equal(t, strconv.Itoa(unittest.GetCount(t, &auth_model.OAuth2Application{}, unittest.Cond("uid = ?", ownerID))), resp.Header().Get("X-Total-Count"))
		assert.Equal(t, created.ID, apps[0].ID)
		for _, listed := range apps {
			assert.Empty(t, listed.ClientSecret)
		}

		appPath := fmt.Sprintf("/%d", created.ID)
		resp = MakeRequest(t, NewRequest(t, "GET", baseURL+appPath).AddTokenAuth(token), http.StatusOK)
		got := DecodeJSON(t, resp, &api.OAuth2Application{})
		assert.Equal(t, created.ClientID, got.ClientID)
		assert.Empty(t, got.ClientSecret)

		for _, otherURL := range otherURLs {
			MakeRequest(t, NewRequest(t, "GET", otherURL+appPath).AddTokenAuth(token), http.StatusNotFound)
			MakeRequest(t, NewRequestWithJSON(t, "PATCH", otherURL+appPath, body).AddTokenAuth(token), http.StatusNotFound)
			MakeRequest(t, NewRequest(t, "DELETE", otherURL+appPath).AddTokenAuth(token), http.StatusNotFound)
		}

		edit := *body
		edit.Name = "renamed-app"
		resp = MakeRequest(t, NewRequestWithJSON(t, "PATCH", baseURL+appPath, &edit).AddTokenAuth(token), http.StatusOK)
		updated := DecodeJSON(t, resp, &api.OAuth2Application{})
		app = unittest.AssertExistsAndLoadBean(t, &auth_model.OAuth2Application{ID: created.ID, Name: edit.Name})
		assert.True(t, app.ValidateClientSecret([]byte(updated.ClientSecret)))

		MakeRequest(t, NewRequest(t, "DELETE", baseURL+appPath).AddTokenAuth(token), http.StatusNoContent)
		unittest.AssertNotExistsBean(t, &auth_model.OAuth2Application{ID: created.ID})
	}
	t.Run("Admin", func(t *testing.T) { testCRUD(t, adminURL, adminToken, 0, orgURL, userURL) })
	t.Run("OrgOwner", func(t *testing.T) { testCRUD(t, orgURL, ownerToken, 3, userURL) })
	t.Run("OrgSiteAdmin", func(t *testing.T) {
		testCRUD(t, orgURL, adminToken, 3, adminURL, "/api/v1/orgs/org17/applications/oauth2")
	})

	MakeRequest(t, NewRequest(t, "GET", adminURL).AddTokenAuth(ownerToken), http.StatusForbidden)
	MakeRequest(t, NewRequest(t, "GET", orgURL).AddTokenAuth(getUserToken(t, "user4", auth_model.AccessTokenScopeAll)), http.StatusForbidden)

	defer test.MockVariableValue(&setting.OAuth2.Enabled, false)()
	MakeRequest(t, NewRequest(t, "GET", orgURL).AddTokenAuth(ownerToken), http.StatusForbidden)
	MakeRequest(t, NewRequest(t, "GET", adminURL).AddTokenAuth(adminToken), http.StatusForbidden)
}
