// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	api "gitea.dev/modules/structs"
	repo_service "gitea.dev/services/repository"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIRepoTeams(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	publicOrgRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32})
	listURL := fmt.Sprintf("/api/v1/repos/%s/teams", publicOrgRepo.FullName())
	user4Token := getUserToken(t, "user4", auth_model.AccessTokenScopeWriteRepository)
	ownerToken := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteRepository)

	req := NewRequest(t, "GET", listURL).AddTokenAuth(ownerToken)
	res := MakeRequest(t, req, http.StatusOK)
	teams := DecodeJSON(t, res, []*api.Team{})
	if assert.Len(t, teams, 2) {
		assert.Equal(t, "Owners", teams[0].Name)
		assert.True(t, teams[0].CanCreateOrgRepo)
		assert.Equal(t, []string{"repo.issues"}, teams[1].Units)
		assert.Equal(t, api.AccessLevelNameOwner, teams[0].Permission)

		assert.Equal(t, "test_team", teams[1].Name)
		assert.False(t, teams[1].CanCreateOrgRepo)
		assert.Equal(t, []string{"repo.issues"}, teams[1].Units)
		assert.Equal(t, api.AccessLevelNameWrite, teams[1].Permission)
	}

	req = NewRequest(t, "GET", listURL+"/Test_Team").AddTokenAuth(ownerToken)
	res = MakeRequest(t, req, http.StatusOK)
	team := DecodeJSON(t, res, &api.Team{})
	assert.Equal(t, teams[1], team)

	req = NewRequest(t, "GET", listURL+"/NonExistingTeam").AddTokenAuth(user4Token)
	notFound := MakeRequest(t, req, http.StatusNotFound).Body.String()

	req = NewRequest(t, "PUT", listURL+"/team1").AddTokenAuth(user4Token)
	MakeRequest(t, req, http.StatusForbidden)

	adminTeam := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 12})
	targetTeam := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2})
	existingTeam := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 7})
	assert.NoError(t, repo_service.TeamAddRepository(t.Context(), adminTeam, publicOrgRepo))
	adminToken := getUserToken(t, "user28", auth_model.AccessTokenScopeWriteRepository)
	req = NewRequest(t, "PUT", listURL+"/"+targetTeam.Name).AddTokenAuth(adminToken)
	MakeRequest(t, req, http.StatusForbidden)
	assert.False(t, repo_service.HasRepository(t.Context(), targetTeam, publicOrgRepo.ID))
	req = NewRequest(t, "DELETE", listURL+"/"+existingTeam.Name).AddTokenAuth(adminToken)
	MakeRequest(t, req, http.StatusForbidden)
	assert.True(t, repo_service.HasRepository(t.Context(), existingTeam, publicOrgRepo.ID))

	req = NewRequest(t, "PUT", listURL+"/team1").AddTokenAuth(ownerToken)
	MakeRequest(t, req, http.StatusNoContent)
	MakeRequest(t, req, http.StatusUnprocessableEntity)

	req = NewRequest(t, "DELETE", listURL+"/team1").AddTokenAuth(ownerToken)
	MakeRequest(t, req, http.StatusNoContent)
	MakeRequest(t, req, http.StatusUnprocessableEntity)

	listTeamNames := func(userName string) (names []string) {
		for _, team := range DecodeJSON(t, MakeRequest(t, NewRequest(t, "GET", listURL).AddBasicAuth(userName), http.StatusOK), []*api.Team{}) {
			names = append(names, team.Name)
		}
		return names
	}
	assert.Empty(t, listTeamNames("user4"))
	assert.Equal(t, []string{existingTeam.Name}, listTeamNames("user15"))
	res = MakeRequest(t, NewRequest(t, "GET", listURL+"/"+existingTeam.Name).AddBasicAuth("user4"), http.StatusNotFound)
	assert.Equal(t, notFound, res.Body.String())

	_, err := db.GetEngine(t.Context()).ID(existingTeam.ID).Cols("visibility").Update(&organization.Team{Visibility: api.VisibleTypeLimited})
	require.NoError(t, err)
	assert.Equal(t, []string{existingTeam.Name}, listTeamNames("user4"))
}
