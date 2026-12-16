// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"
	repo_service "gitea.dev/services/repository"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
)

func TestAPIRepoTeams(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	// publicOrgRepo = org3/repo21
	publicOrgRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32})
	// user4
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	session := loginUser(t, user.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

	// ListTeams
	ownerToken := getUserToken(t, "user2", auth_model.AccessTokenScopeReadRepository)
	req := NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/teams", publicOrgRepo.FullName())).
		AddTokenAuth(ownerToken)
	res := MakeRequest(t, req, http.StatusOK)
	body := res.Body.String()
	teams := DecodeJSON(t, res, []*api.Team{})
	assert.NotContains(t, body, `"organization"`)
	if assert.Len(t, teams, 2) {
		assert.Equal(t, "Owners", teams[0].Name)
		assert.True(t, teams[0].CanCreateOrgRepo)
		assert.Equal(t, []string{"repo.issues"}, teams[1].Units) // legacy dirty data, although the team.authorize is "owner", the units are also responded
		assert.Equal(t, api.AccessLevelNameOwner, teams[0].Permission)

		assert.Equal(t, "test_team", teams[1].Name)
		assert.False(t, teams[1].CanCreateOrgRepo)
		assert.Equal(t, []string{"repo.issues"}, teams[1].Units)
		assert.Equal(t, api.AccessLevelNameWrite, teams[1].Permission) // legacy dirty data, although the team.authorize is "write", the units are also responded
	}

	// IsTeam
	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/teams/%s", publicOrgRepo.FullName(), "Test_Team")).
		AddTokenAuth(ownerToken)
	res = MakeRequest(t, req, http.StatusOK)
	team := DecodeJSON(t, res, &api.Team{})
	assert.Equal(t, teams[1], team)

	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/teams/%s", publicOrgRepo.FullName(), "NonExistingTeam")).
		AddTokenAuth(token)
	notFound := MakeRequest(t, req, http.StatusNotFound)

	// user4 is no repository admin and can't see the private teams: they are hidden like a team that doesn't exist
	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/teams/%s", publicOrgRepo.FullName(), "Test_Team")).
		AddTokenAuth(token)
	res = MakeRequest(t, req, http.StatusNotFound)
	assert.Equal(t, notFound.Body.String(), res.Body.String())
	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/teams", publicOrgRepo.FullName())).
		AddTokenAuth(token)
	assert.Empty(t, DecodeJSON(t, MakeRequest(t, req, http.StatusOK), []*api.Team{}))

	// user15 is a member of test_team only
	req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/teams", publicOrgRepo.FullName())).
		AddTokenAuth(getUserToken(t, "user15", auth_model.AccessTokenScopeReadRepository))
	memberTeams := DecodeJSON(t, MakeRequest(t, req, http.StatusOK), []*api.Team{})
	if assert.Len(t, memberTeams, 1) {
		assert.Equal(t, "test_team", memberTeams[0].Name)
	}

	// AddTeam with user4
	req = NewRequest(t, "PUT", fmt.Sprintf("/api/v1/repos/%s/teams/%s", publicOrgRepo.FullName(), "team1")).
		AddTokenAuth(token)
	MakeRequest(t, req, http.StatusForbidden)

	adminTeam := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 12})
	targetTeam := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2})
	existingTeam := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 7})
	assert.NoError(t, repo_service.TeamAddRepository(t.Context(), adminTeam, publicOrgRepo))
	user = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28})
	token = getUserToken(t, user.Name, auth_model.AccessTokenScopeWriteRepository)
	req = NewRequest(t, "PUT", fmt.Sprintf("/api/v1/repos/%s/teams/%s", publicOrgRepo.FullName(), targetTeam.Name)).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusForbidden)
	assert.False(t, repo_service.HasRepository(t.Context(), targetTeam, publicOrgRepo.ID))
	req = NewRequest(t, "DELETE", fmt.Sprintf("/api/v1/repos/%s/teams/%s", publicOrgRepo.FullName(), existingTeam.Name)).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusForbidden)
	assert.True(t, repo_service.HasRepository(t.Context(), existingTeam, publicOrgRepo.ID))

	// AddTeam with user2
	user = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	session = loginUser(t, user.Name)
	token = getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
	req = NewRequest(t, "PUT", fmt.Sprintf("/api/v1/repos/%s/teams/%s", publicOrgRepo.FullName(), "team1")).
		AddTokenAuth(token)
	MakeRequest(t, req, http.StatusNoContent)
	MakeRequest(t, req, http.StatusUnprocessableEntity) // test duplicate request

	// DeleteTeam
	req = NewRequest(t, "DELETE", fmt.Sprintf("/api/v1/repos/%s/teams/%s", publicOrgRepo.FullName(), "team1")).
		AddTokenAuth(token)
	MakeRequest(t, req, http.StatusNoContent)
	MakeRequest(t, req, http.StatusUnprocessableEntity) // test duplicate request
}
