// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"strconv"
	"testing"

	auth_model "gitea.dev/models/auth"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	repo_service "gitea.dev/services/repository"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrgGroupPrivateInvariant(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), repo3, 3)) // org3/secret is private
	session := loginUser(t, "user2")

	t.Run("APIPatch", func(t *testing.T) {
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
		req := NewRequestWithJSON(t, "PATCH", "/api/v1/repos/org3/repo3", &api.EditRepoOption{Private: new(false)}).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusUnprocessableEntity)

		req = NewRequest(t, "GET", "/api/v1/repos/org3/repo3").AddTokenAuth(token)
		apiRepo := DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.Repository{})
		assert.True(t, apiRepo.Private)
		require.NotNil(t, apiRepo.Group)
		assert.Equal(t, api.RepositoryGroup{ID: 3, FullPath: "secret"}, *apiRepo.Group)
	})

	t.Run("WebVisibility", func(t *testing.T) {
		req := NewRequestWithValues(t, "POST", "/org3/repo3/settings", map[string]string{"action": "visibility", "private": "false"})
		resp := session.MakeRequest(t, req, http.StatusBadRequest)
		assert.NotEmpty(t, test.ParseJSONError(resp.Body.Bytes()).ErrorMessage)
		assert.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3}).IsPrivate)
	})

	t.Run("PublicAccess", func(t *testing.T) {
		req := NewRequestWithValues(t, "POST", "/org3/repo3/settings/public_access", map[string]string{
			"repo-unit-access-" + strconv.Itoa(int(unit.TypeCode)): "anonymous-read",
		})
		session.MakeRequest(t, req, http.StatusSeeOther)
		u := unittest.AssertExistsAndLoadBean(t, &repo_model.RepoUnit{RepoID: 3, Type: unit.TypeCode})
		assert.Zero(t, u.AnonymousAccessMode)
		MakeRequest(t, NewRequest(t, "GET", "/org3/repo3"), http.StatusNotFound)
	})
}
