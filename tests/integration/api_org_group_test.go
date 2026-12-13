// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"
	repo_service "gitea.dev/services/repository"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIOrgGroup(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	ownerToken := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteOrganization, auth_model.AccessTokenScopeWriteRepository)
	memberToken := getUserToken(t, "user4", auth_model.AccessTokenScopeWriteOrganization)
	publicOnlyToken := getUserToken(t, "user2", auth_model.AccessTokenScopePublicOnly, auth_model.AccessTokenScopeWriteOrganization)
	listGroups := func(url, token string) ([]*api.OrgGroup, string) {
		req := NewRequest(t, "GET", url)
		if token != "" {
			req.AddTokenAuth(token)
		}
		resp := MakeRequest(t, req, http.StatusOK)
		return DecodeJSON(t, resp, []*api.OrgGroup{}), resp.Header().Get("X-Total-Count")
	}

	t.Run("Visibility", func(t *testing.T) {
		groups, total := listGroups("/api/v1/orgs/org3/groups", "")
		require.Len(t, groups, 1)
		assert.Equal(t, "platform", groups[0].Name)
		assert.Equal(t, "1", total)
		groups, _ = listGroups("/api/v1/orgs/org3/groups", ownerToken)
		assert.Len(t, groups, 2)
		groups, _ = listGroups("/api/v1/orgs/org3/groups", publicOnlyToken)
		assert.Len(t, groups, 1, "public-only tokens see public groups")
		groups, _ = listGroups("/api/v1/orgs/org3/groups?limit=1&page=2", ownerToken)
		assert.Len(t, groups, 1)

		MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs/org3/groups/3"), http.StatusNotFound)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs/org3/groups/3/repos").AddTokenAuth(memberToken), http.StatusNotFound)
		resp := MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs/org3/groups/2").AddTokenAuth(ownerToken), http.StatusOK)
		group := DecodeJSON(t, resp, &api.OrgGroup{})
		assert.Equal(t, "platform/Backend", group.FullPath)
		assert.Equal(t, api.GroupVisibilityPublic, group.Visibility)
		subgroups, _ := listGroups("/api/v1/orgs/org3/groups/1/groups", "")
		require.Len(t, subgroups, 1)
		assert.EqualValues(t, 2, subgroups[0].ID)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs/org6/groups/1"), http.StatusNotFound)
	})

	t.Run("NameOfHiddenGroup", func(t *testing.T) { // "secret" is a private top-level group, answered like a repository
		resp := MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/orgs/org3/repos", &api.CreateRepoOption{Name: "secret"}).AddTokenAuth(ownerToken), http.StatusConflict)
		assert.Contains(t, resp.Body.String(), "repository already exists")
		resp = MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/org3/repo3", &api.EditRepoOption{Name: new("secret")}).AddTokenAuth(ownerToken), http.StatusUnprocessableEntity)
		assert.Contains(t, resp.Body.String(), "repository already exists")
	})

	t.Run("Manage", func(t *testing.T) {
		req := NewRequestWithJSON(t, "POST", "/api/v1/orgs/org3/groups", &api.CreateOrgGroupOption{Name: "infra", ParentID: 1}).AddTokenAuth(ownerToken)
		infra := DecodeJSON(t, MakeRequest(t, req, http.StatusCreated), &api.OrgGroup{})
		assert.Equal(t, "platform/infra", infra.FullPath)

		MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/orgs/org3/groups", &api.CreateOrgGroupOption{Name: "nope"}).AddTokenAuth(memberToken), http.StatusForbidden)
		MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/orgs/org3/groups", &api.CreateOrgGroupOption{Name: "nope"}).AddTokenAuth(publicOnlyToken), http.StatusForbidden)
		MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/orgs/org3/groups", &api.CreateOrgGroupOption{Name: "repo21"}).AddTokenAuth(ownerToken), http.StatusConflict)
		MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/orgs/org3/groups", &api.CreateOrgGroupOption{Name: "x", ParentID: 99}).AddTokenAuth(ownerToken), http.StatusUnprocessableEntity)

		url := fmt.Sprintf("/api/v1/orgs/org3/groups/%d", infra.ID)
		name, top := "infrastructure", int64(0)
		resp := MakeRequest(t, NewRequestWithJSON(t, "PATCH", url, &api.EditOrgGroupOption{Name: &name, ParentID: &top}).AddTokenAuth(ownerToken), http.StatusOK)
		assert.Equal(t, "infrastructure", DecodeJSON(t, resp, &api.OrgGroup{}).FullPath)
		private := api.GroupVisibilityPrivate
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/orgs/org3/groups/1", &api.EditOrgGroupOption{Visibility: &private}).AddTokenAuth(ownerToken), http.StatusBadRequest)
		cycle := int64(2) // platform/Backend is a subgroup of platform
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/orgs/org3/groups/1", &api.EditOrgGroupOption{Description: &name, ParentID: &cycle}).AddTokenAuth(ownerToken), http.StatusUnprocessableEntity)
		assert.NotEqual(t, name, unittest.AssertExistsAndLoadBean(t, &organization.Group{ID: 1}).Description, "a move into a cycle changes nothing")
		public, secretParent := api.GroupVisibilityPublic, int64(3)
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", url, &api.EditOrgGroupOption{Description: &name, Visibility: &public, ParentID: &secretParent}).AddTokenAuth(ownerToken), http.StatusUnprocessableEntity)
		renamed, missing := "renamed", int64(99)
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/orgs/org3/groups/1", &api.EditOrgGroupOption{Name: &renamed, ParentID: &missing}).AddTokenAuth(ownerToken), http.StatusUnprocessableEntity)
		assert.Equal(t, "platform", unittest.AssertExistsAndLoadBean(t, &organization.Group{ID: 1}).Name, "a failed move changes nothing")

		MakeRequest(t, NewRequest(t, "DELETE", "/api/v1/orgs/org3/groups/1").AddTokenAuth(ownerToken), http.StatusConflict)
		MakeRequest(t, NewRequest(t, "DELETE", url).AddTokenAuth(ownerToken), http.StatusNoContent)
		unittest.AssertNotExistsBean(t, &organization.Group{ID: infra.ID})
	})

	t.Run("Repositories", func(t *testing.T) {
		req := NewRequestWithJSON(t, "POST", "/api/v1/orgs/org3/repos", &api.CreateRepoOption{Name: "api-grouped", GroupID: 2}).AddTokenAuth(ownerToken)
		created := DecodeJSON(t, MakeRequest(t, req, http.StatusCreated), &api.Repository{})
		require.NotNil(t, created.Group)
		assert.Equal(t, "platform/Backend", created.Group.FullPath)
		MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/orgs/org3/repos", &api.CreateRepoOption{Name: "api-public-secret", GroupID: 3}).AddTokenAuth(ownerToken), http.StatusBadRequest)

		group := int64(1)
		resp := MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/org3/repo21", &api.EditRepoOption{GroupID: &group}).AddTokenAuth(ownerToken), http.StatusOK)
		assert.Equal(t, "platform", DecodeJSON(t, resp, &api.Repository{}).Group.FullPath)
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/org3/api-grouped", &api.EditRepoOption{GroupID: &group}).AddTokenAuth(ownerToken), http.StatusForbidden)

		top, missing, desc := int64(0), int64(99), "changed"
		publicOnlyRepoToken := getUserToken(t, "user2", auth_model.AccessTokenScopePublicOnly, auth_model.AccessTokenScopeWriteRepository)
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/org3/repo21", &api.EditRepoOption{GroupID: &top}).AddTokenAuth(publicOnlyRepoToken), http.StatusForbidden)
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/org3/repo21", &api.EditRepoOption{Description: &desc, GroupID: &missing}).AddTokenAuth(ownerToken), http.StatusUnprocessableEntity)
		assert.NotEqual(t, desc, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32}).Description, "a failed move changes nothing")

		private, public, secret := true, false, int64(3)
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/org3/repo21", &api.EditRepoOption{Private: &public, Description: &desc, GroupID: &secret}).AddTokenAuth(ownerToken), http.StatusUnprocessableEntity)
		assert.NotEqual(t, desc, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32}).Description, "publishing into a private group changes nothing")

		collaborator := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
		require.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32}), collaborator, perm.AccessModeAdmin))
		collaboratorToken := getUserToken(t, "user5", auth_model.AccessTokenScopeWriteRepository)
		hidden := MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/org3/repo21", &api.EditRepoOption{GroupID: &secret}).AddTokenAuth(collaboratorToken), http.StatusUnprocessableEntity)
		gone := MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/org3/repo21", &api.EditRepoOption{GroupID: &missing}).AddTokenAuth(collaboratorToken), http.StatusUnprocessableEntity)
		assert.JSONEq(t, gone.Body.String(), hidden.Body.String(), "a hidden group answers like a missing one")

		resp = MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/org3/repo21", &api.EditRepoOption{Private: &private, GroupID: &secret}).AddTokenAuth(ownerToken), http.StatusOK)
		assert.Equal(t, "secret", DecodeJSON(t, resp, &api.Repository{}).Group.FullPath, "a repository can become private and enter a private group in one request")
		resp = MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/org3/repo21", &api.EditRepoOption{Private: &public, GroupID: &group}).AddTokenAuth(ownerToken), http.StatusOK)
		published := DecodeJSON(t, resp, &api.Repository{})
		assert.False(t, published.Private, "a repository can leave a private group and become public in one request")
		assert.Equal(t, "platform", published.Group.FullPath)

		resp = MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs/org3/groups/1/repos").AddTokenAuth(ownerToken), http.StatusOK)
		repos := DecodeJSON(t, resp, []*api.Repository{})
		require.Len(t, repos, 1)
		assert.Equal(t, "repo21", repos[0].Name)
		assert.Equal(t, "1", resp.Header().Get("X-Total-Count"))
	})

	t.Run("TeamScope", func(t *testing.T) {
		MakeRequest(t, NewRequest(t, "PUT", "/api/v1/teams/2/groups/1").AddTokenAuth(memberToken), http.StatusForbidden)
		MakeRequest(t, NewRequest(t, "PUT", "/api/v1/teams/2/groups/1").AddTokenAuth(ownerToken), http.StatusNoContent)
		assert.True(t, unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2}).IsGroupScoped)
		groups, _ := listGroups("/api/v1/teams/2/groups", ownerToken)
		require.Len(t, groups, 1)
		assert.Equal(t, "platform", groups[0].Name)
		apiGrouped := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerID: 3, LowerName: "api-grouped"}) // in platform/Backend
		unittest.AssertExistsAndLoadBean(t, &organization.TeamRepo{TeamID: 2, RepoID: apiGrouped.ID})

		MakeRequest(t, NewRequest(t, "PUT", "/api/v1/teams/1/groups/1").AddTokenAuth(ownerToken), http.StatusUnprocessableEntity)
		MakeRequest(t, NewRequest(t, "PUT", "/api/v1/teams/2/groups/99").AddTokenAuth(ownerToken), http.StatusNotFound)
		MakeRequest(t, NewRequest(t, "DELETE", "/api/v1/teams/2/groups/1").AddTokenAuth(ownerToken), http.StatusNoContent)
		MakeRequest(t, NewRequest(t, "DELETE", "/api/v1/teams/2/groups/1").AddTokenAuth(ownerToken), http.StatusNotFound)
		assert.True(t, unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2}).IsGroupScoped, "a team without groups stays scoped to groups")
		unittest.AssertNotExistsBean(t, &organization.TeamRepo{TeamID: 2, RepoID: apiGrouped.ID})

		includeAll := true
		req := NewRequestWithJSON(t, "PATCH", "/api/v1/teams/2", &api.EditTeamOption{Name: "team1", IncludesAllRepositories: &includeAll}).AddTokenAuth(ownerToken)
		MakeRequest(t, req, http.StatusOK)
		team := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2})
		assert.True(t, team.IncludesAllRepositories)
		assert.False(t, team.IsGroupScoped, "legacy includes_all_repositories switches to all repositories")
	})
}
