// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	"gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/structs"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/services/convert"
	repo_service "gitea.dev/services/repository"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
)

func TestAPITeam(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	t.Run("Search", func(t *testing.T) {
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		org := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 17})

		token := getUserToken(t, user.Name, auth_model.AccessTokenScopeReadOrganization)
		req := NewRequestf(t, "GET", "/api/v1/orgs/%s/teams/search?q=%s", org.Name, "_team").
			AddTokenAuth(token)
		resp := MakeRequest(t, req, http.StatusOK)
		body := resp.Body.String()
		results := DecodeJSON(t, resp, &TeamSearchResults{})
		assert.NotContains(t, body, `"organization"`)
		assert.NotEmpty(t, results.Data)
		assert.Len(t, results.Data, 1)
		assert.Equal(t, "test_team", results.Data[0].Name)

		req = NewRequestf(t, "GET", "/api/v1/orgs/%s/teams", org.Name).AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)
		body = resp.Body.String()
		teams := DecodeJSON(t, resp, []*api.Team{})
		assert.NotEmpty(t, teams)
		assert.NotContains(t, body, `"organization"`)

		// no access if not organization member
		user5 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
		token5 := getUserToken(t, user5.Name, auth_model.AccessTokenScopeReadOrganization)

		req = NewRequestf(t, "GET", "/api/v1/orgs/%s/teams/search?q=%s", org.Name, "team").
			AddTokenAuth(token5)
		MakeRequest(t, req, http.StatusForbidden)
	})

	t.Run("GetTeamRepo", func(t *testing.T) {
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 15})
		teamRepo := unittest.AssertExistsAndLoadBean(t, &repo.Repository{ID: 24})
		team := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 5})

		token := getUserToken(t, user.Name, auth_model.AccessTokenScopeReadOrganization)
		req := NewRequestf(t, "GET", "/api/v1/teams/%d/repos/%s/", team.ID, teamRepo.FullName()).
			AddTokenAuth(token)
		resp := MakeRequest(t, req, http.StatusOK)
		DecodeJSON(t, resp, &api.Repository{})
		assert.Equal(t, "big_test_private_4", teamRepo.Name)

		// no access if not organization member
		user5 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
		token5 := getUserToken(t, user5.Name, auth_model.AccessTokenScopeReadOrganization)

		req = NewRequestf(t, "GET", "/api/v1/teams/%d/repos/%s/", team.ID, teamRepo.FullName()).
			AddTokenAuth(token5)
		MakeRequest(t, req, http.StatusNotFound)

		// user28 is an org3 member on team 12 only, without access to the private repo3 and repo5:
		// a repo they cannot access or that is not on the team must answer exactly like a missing one
		limitedTeam := &organization.Team{OrgID: 3, LowerName: "limited-repos", Name: "limited-repos", AccessMode: perm.AccessModeRead, Visibility: structs.VisibleTypeLimited}
		assert.NoError(t, db.Insert(t.Context(), limitedTeam))
		assert.NoError(t, db.Insert(t.Context(), &organization.TeamRepo{OrgID: 3, TeamID: limitedTeam.ID, RepoID: 3}))
		token28 := getUserToken(t, "user28", auth_model.AccessTokenScopeWriteOrganization)
		notFoundBody := func(method string, teamID int64, repoName string) string {
			req := NewRequestf(t, method, "/api/v1/teams/%d/repos/org3/%s", teamID, repoName).AddTokenAuth(token28)
			return MakeRequest(t, req, http.StatusNotFound).Body.String()
		}
		missing := notFoundBody("GET", limitedTeam.ID, "no-such-repo")
		assert.Equal(t, missing, notFoundBody("GET", limitedTeam.ID, "repo3"))
		assert.Equal(t, missing, notFoundBody("GET", limitedTeam.ID, "repo5"))
		assert.Equal(t, missing, notFoundBody("GET", limitedTeam.ID, "repo21"))
		assert.Equal(t, missing, notFoundBody("PUT", 12, "no-such-repo"))
		assert.Equal(t, missing, notFoundBody("PUT", 12, "repo3"))
		assert.Equal(t, missing, notFoundBody("DELETE", 12, "repo3"))
	})

	t.Run("CRUD", func(t *testing.T) {
		teamUser := unittest.AssertExistsAndLoadBean(t, &organization.TeamUser{ID: 1})
		team := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: teamUser.TeamID})
		org := unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: teamUser.OrgID})
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: teamUser.UID})

		session := loginUser(t, user.Name)
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadOrganization)
		req := NewRequestf(t, "GET", "/api/v1/teams/%d", teamUser.TeamID).
			AddTokenAuth(token)
		resp := MakeRequest(t, req, http.StatusOK)

		apiTeam := DecodeJSON(t, resp, &api.Team{})
		assert.Equal(t, team.ID, apiTeam.ID)
		assert.Equal(t, team.Name, apiTeam.Name)
		assert.Equal(t, convert.ToOrganization(t.Context(), org), apiTeam.Organization)

		// non team member user will not access the teams details
		teamUser2 := unittest.AssertExistsAndLoadBean(t, &organization.TeamUser{ID: 3})
		user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: teamUser2.UID})

		session = loginUser(t, user2.Name)
		token = getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadOrganization)
		req = NewRequestf(t, "GET", "/api/v1/teams/%d", teamUser.TeamID).
			AddTokenAuth(token)
		_ = MakeRequest(t, req, http.StatusForbidden)

		req = NewRequestf(t, "GET", "/api/v1/teams/%d", teamUser.TeamID)
		_ = MakeRequest(t, req, http.StatusUnauthorized)

		// Get an admin user able to create, update and delete teams.
		user = unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
		session = loginUser(t, user.Name)
		token = getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteOrganization)

		org = unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 6})

		// Create team.
		defer test.MockVariableValue(&setting.Service.DefaultTeamVisibilityMode, api.VisibleTypeLimited)()
		teamToCreate := &api.CreateTeamOption{
			Name:                    "team1",
			Description:             "team one",
			IncludesAllRepositories: true,
			Permission:              "read",
			Units:                   []string{"repo.code", "repo.issues"},
		}
		req = NewRequestWithJSON(t, "POST", fmt.Sprintf("/api/v1/orgs/%s/teams", org.Name), teamToCreate).
			AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusCreated)
		apiTeam = DecodeJSON(t, resp, &api.Team{})
		assert.Equal(t, convert.ToOrganization(t.Context(), org), apiTeam.Organization)
		expectedTeamUnitsMap := map[string]string{"repo.code": "read", "repo.issues": "read"}
		checkTeamResponse(t, "CreateTeam1", apiTeam, teamToCreate.Name, teamToCreate.Description, teamToCreate.IncludesAllRepositories, api.AccessLevelNameNone, expectedTeamUnitsMap)
		checkTeamBean(t, apiTeam.ID, teamToCreate.Name, teamToCreate.Description, teamToCreate.IncludesAllRepositories, api.AccessLevelNameNone, expectedTeamUnitsMap)
		assert.Equal(t, api.TeamVisibilityLimited, apiTeam.Visibility)
		teamID := apiTeam.ID

		MakeRequest(t, NewRequestWithJSON(t, "POST", fmt.Sprintf("/api/v1/orgs/%s/teams", org.Name), teamToCreate).AddTokenAuth(token), http.StatusConflict)
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/teams/%d", teamID), api.EditTeamOption{Name: "team13NotCreators"}).AddTokenAuth(token), http.StatusConflict)

		// Edit team.
		editDescription := "team 1"
		editFalse := false
		teamToEdit := &api.EditTeamOption{
			Name:                    "teamone",
			Description:             &editDescription,
			Permission:              "admin",
			IncludesAllRepositories: &editFalse,
		}

		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/teams/%d", teamID), teamToEdit).
			AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)
		apiTeam = DecodeJSON(t, resp, &api.Team{})
		assert.Equal(t, convert.ToOrganization(t.Context(), org), apiTeam.Organization)
		checkTeamResponse(t, "EditTeam1", apiTeam, teamToEdit.Name, *teamToEdit.Description, *teamToEdit.IncludesAllRepositories, api.AccessLevelName(teamToEdit.Permission), nil)
		checkTeamBean(t, apiTeam.ID, teamToEdit.Name, *teamToEdit.Description, *teamToEdit.IncludesAllRepositories, api.AccessLevelName(teamToEdit.Permission), nil)

		// Edit team Description only
		editDescription = "first team"
		teamToEditDesc := api.EditTeamOption{Description: &editDescription}
		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/teams/%d", teamID), teamToEditDesc).
			AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)
		apiTeam = DecodeJSON(t, resp, &api.Team{})
		checkTeamResponse(t, "EditTeam1_DescOnly", apiTeam, teamToEdit.Name, *teamToEditDesc.Description, *teamToEdit.IncludesAllRepositories, api.AccessLevelName(teamToEdit.Permission), nil)
		checkTeamBean(t, apiTeam.ID, teamToEdit.Name, *teamToEditDesc.Description, *teamToEdit.IncludesAllRepositories, api.AccessLevelName(teamToEdit.Permission), nil)

		// Edit team to granular permissions, team's permission should be reset to none
		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/teams/%d", teamID), api.EditTeamOption{
			Permission: "read",
			Units:      []string{"repo.code", "repo.issues"},
		}).AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)
		apiTeam = DecodeJSON(t, resp, &api.Team{})
		checkTeamResponse(t, "EditTeam1_Granular", apiTeam, teamToEdit.Name, editDescription, editFalse, api.AccessLevelNameNone, expectedTeamUnitsMap)
		checkTeamBean(t, teamID, teamToEdit.Name, editDescription, editFalse, api.AccessLevelNameNone, expectedTeamUnitsMap)

		// Read team.
		teamRead := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: teamID})
		assert.NoError(t, teamRead.LoadUnits(t.Context()))
		req = NewRequestf(t, "GET", "/api/v1/teams/%d", teamID).
			AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)
		apiTeam = DecodeJSON(t, resp, &api.Team{})
		checkTeamResponse(t, "ReadTeam1", apiTeam, teamRead.Name, *teamToEditDesc.Description, teamRead.IncludesAllRepositories, api.AccessLevelName(teamRead.AccessMode.ToString()), teamRead.GetUnitsMap())

		// Delete team.
		req = NewRequestf(t, "DELETE", "/api/v1/teams/%d", teamID).
			AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)
		unittest.AssertNotExistsBean(t, &organization.Team{ID: teamID})

		// create team again via UnitsMap (granular: do not send permission=write).
		teamToCreate = &api.CreateTeamOption{
			Name:                    "team2",
			Description:             "team two",
			IncludesAllRepositories: true,
			UnitsMap:                map[string]string{"repo.code": "read", "repo.issues": "write", "repo.wiki": "none"},
			Visibility:              api.TeamVisibilityPrivate,
		}
		req = NewRequestWithJSON(t, "POST", fmt.Sprintf("/api/v1/orgs/%s/teams", org.Name), teamToCreate).
			AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusCreated)
		apiTeam = DecodeJSON(t, resp, &api.Team{})
		checkTeamResponse(t, "CreateTeam2", apiTeam, teamToCreate.Name, teamToCreate.Description, teamToCreate.IncludesAllRepositories, api.AccessLevelNameNone, teamToCreate.UnitsMap)
		checkTeamBean(t, apiTeam.ID, teamToCreate.Name, teamToCreate.Description, teamToCreate.IncludesAllRepositories, api.AccessLevelNameNone, teamToCreate.UnitsMap)
		assert.Equal(t, api.TeamVisibilityPrivate, apiTeam.Visibility)
		teamID = apiTeam.ID

		// Create a team with permission=write, then edit it to granular permissions later, team's permission should be reset to none
		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/teams/%d", teamID), api.EditTeamOption{
			Permission: "write",
		}).AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)
		apiTeam = DecodeJSON(t, resp, &api.Team{})
		checkTeamResponse(t, "EditTeam2_Write", apiTeam, teamToCreate.Name, teamToCreate.Description, teamToCreate.IncludesAllRepositories, api.AccessLevelNameWrite, nil)
		checkTeamBean(t, teamID, teamToCreate.Name, teamToCreate.Description, teamToCreate.IncludesAllRepositories, api.AccessLevelNameWrite, nil)

		// Edit team.
		editDescription = "team 1"
		editFalse = false
		teamToEdit = &api.EditTeamOption{
			Name:                    "teamtwo",
			Description:             &editDescription,
			IncludesAllRepositories: &editFalse,
			UnitsMap:                map[string]string{"repo.code": "read", "repo.pulls": "read", "repo.releases": "write"},
		}

		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/teams/%d", teamID), teamToEdit).
			AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)
		apiTeam = DecodeJSON(t, resp, &api.Team{})
		checkTeamResponse(t, "EditTeam2", apiTeam, teamToEdit.Name, *teamToEdit.Description, *teamToEdit.IncludesAllRepositories, api.AccessLevelNameNone, teamToEdit.UnitsMap)
		checkTeamBean(t, apiTeam.ID, teamToEdit.Name, *teamToEdit.Description, *teamToEdit.IncludesAllRepositories, api.AccessLevelNameNone, teamToEdit.UnitsMap)

		// Edit team Description only
		editDescription = "second team"
		teamToEditDesc = api.EditTeamOption{Description: &editDescription}
		req = NewRequestWithJSON(t, "PATCH", fmt.Sprintf("/api/v1/teams/%d", teamID), teamToEditDesc).
			AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)
		apiTeam = DecodeJSON(t, resp, &api.Team{})
		checkTeamResponse(t, "EditTeam2_DescOnly", apiTeam, teamToEdit.Name, *teamToEditDesc.Description, *teamToEdit.IncludesAllRepositories, api.AccessLevelNameNone, teamToEdit.UnitsMap)
		checkTeamBean(t, apiTeam.ID, teamToEdit.Name, *teamToEditDesc.Description, *teamToEdit.IncludesAllRepositories, api.AccessLevelNameNone, teamToEdit.UnitsMap)

		// Read team.
		teamRead = unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: teamID})
		req = NewRequestf(t, "GET", "/api/v1/teams/%d", teamID).
			AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)
		apiTeam = DecodeJSON(t, resp, &api.Team{})
		assert.NoError(t, teamRead.LoadUnits(t.Context()))
		checkTeamResponse(t, "ReadTeam2", apiTeam, teamRead.Name, *teamToEditDesc.Description, teamRead.IncludesAllRepositories, api.AccessLevelName(teamRead.AccessMode.ToString()), teamRead.GetUnitsMap())

		// Delete team.
		req = NewRequestf(t, "DELETE", "/api/v1/teams/%d", teamID).
			AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)
		unittest.AssertNotExistsBean(t, &organization.Team{ID: teamID})
	})

	t.Run("RenameOwnerTeam", func(t *testing.T) {
		ownerTeam := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 1, Name: organization.OwnerTeamName})
		token := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteOrganization)
		teamURL := fmt.Sprintf("/api/v1/teams/%d", ownerTeam.ID)

		// the owner team can be renamed and is still identified as the owner team
		req := NewRequestWithJSON(t, "PATCH", teamURL, api.EditTeamOption{Name: "Admins"}).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusOK)
		renamed, err := organization.GetOwnerTeam(t.Context(), ownerTeam.OrgID)
		assert.NoError(t, err)
		assert.Equal(t, ownerTeam.ID, renamed.ID)
		assert.Equal(t, "Admins", renamed.Name)

		// names must stay unique within the organization
		otherTeam := unittest.AssertExistsAndLoadBean(t, &organization.Team{OrgID: ownerTeam.OrgID, Name: "test_team"})
		req = NewRequestWithJSON(t, "PATCH", teamURL, api.EditTeamOption{Name: otherTeam.Name}).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusConflict)

		description := "owner team"
		req = NewRequestWithJSON(t, "PATCH", teamURL, api.EditTeamOption{Name: organization.OwnerTeamName, Description: &description}).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusOK)
		unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: ownerTeam.ID, Name: organization.OwnerTeamName, Description: description})
	})

	t.Run("VisibilityAccess", func(t *testing.T) {
		insertTestTeam := func(t *testing.T, orgID int64, name string, visibility structs.VisibleType) *organization.Team {
			t.Helper()
			team := &organization.Team{
				OrgID:      orgID,
				LowerName:  name,
				Name:       name,
				AccessMode: perm.AccessModeRead,
				Visibility: visibility,
			}
			assert.NoError(t, db.Insert(t.Context(), team))
			return team
		}

		limitedTeam := insertTestTeam(t, 3, "limited-team", structs.VisibleTypeLimited)

		// Org member who can read a limited team must not mutate its repos without membership.
		memberSession := loginUser(t, "user4")
		token := getTokenForLoggedInUser(t, memberSession, auth_model.AccessTokenScopeWriteOrganization)
		req := NewRequestf(t, "PUT", "/api/v1/teams/%d/repos/org3/repo3", limitedTeam.ID).
			AddTokenAuth(token)
		MakeRequest(t, req, http.StatusForbidden)

		publicTeam := insertTestTeam(t, 23, "public-team", structs.VisibleTypePublic)

		// Public team in a private org must not be readable by outsiders.
		outsider := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		token = getUserToken(t, outsider.Name, auth_model.AccessTokenScopeReadOrganization)
		req = NewRequestf(t, "GET", "/api/v1/teams/%d", publicTeam.ID).
			AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNotFound)

		// Member lookup must require org membership even for public teams.
		req = NewRequestf(t, "GET", "/api/v1/teams/%d/members/%s", publicTeam.ID, outsider.Name).
			AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNotFound)

		// A limited team's repo list must not leak repos the viewer cannot access.
		// repo3 is private; user28 is an org3 member (team12, no repo access) who can
		// read the limited team but has no access to repo3.
		assert.NoError(t, db.Insert(t.Context(), &organization.TeamRepo{OrgID: 3, TeamID: limitedTeam.ID, RepoID: 3}))
		user28 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28})
		token28 := getUserToken(t, user28.Name, auth_model.AccessTokenScopeReadOrganization)

		req = NewRequestf(t, "GET", "/api/v1/teams/%d/repos", limitedTeam.ID).AddTokenAuth(token28)
		resp := MakeRequest(t, req, http.StatusOK)
		var repos []*api.Repository
		DecodeJSON(t, resp, &repos)
		for _, r := range repos {
			assert.NotEqual(t, int64(3), r.ID, "must not leak inaccessible private repo3")
		}

		// The single-repo lookup must not confirm an inaccessible repo's existence.
		req = NewRequestf(t, "GET", "/api/v1/teams/%d/repos/org3/repo3", limitedTeam.ID).AddTokenAuth(token28)
		MakeRequest(t, req, http.StatusNotFound)

		defer test.MockVariableValue(&setting.API.DefaultPagingNum, 1)()
		resp = memberSession.MakeRequest(t, NewRequest(t, "GET", "/org/org3/teams"), http.StatusOK)
		teamsPage := NewHTMLParser(t, resp.Body)
		AssertHTMLElement(t, teamsPage, `.team-item-header a[href$="/teams/limited-team"] strong`, true)
		AssertHTMLElement(t, teamsPage, `.team-item-header a[href$="/teams/team1"] strong`, true)
		memberSession.MakeRequest(t, NewRequest(t, "GET", "/org/org3/teams/team1"), http.StatusOK)
	})

	t.Run("AddPrivateMember", func(t *testing.T) {
		MakeRequest(t, NewRequest(t, "PUT", "/api/v1/teams/1/members/user31").AddBasicAuth("user2"), http.StatusNotFound)
		MakeRequest(t, NewRequest(t, "PUT", "/api/v1/teams/1/members/org6").AddBasicAuth("user2"), http.StatusUnprocessableEntity)
		loginUser(t, "user2").MakeRequest(t, NewRequestWithValues(t, "POST", "/org/org3/teams/owners/action/add", map[string]string{"uname": "user31"}), http.StatusSeeOther)
		unittest.AssertNotExistsBean(t, &organization.TeamUser{TeamID: 1, UID: 31})
	})

	t.Run("RepositoryAccess", func(t *testing.T) {
		team := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 12})
		org := unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: team.OrgID})
		assert.False(t, org.RepoAdminChangeTeamAccess)
		targetRepo := unittest.AssertExistsAndLoadBean(t, &repo.Repository{ID: 32, OwnerID: org.ID})
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28})
		assert.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), targetRepo, user, perm.AccessModeAdmin))

		token := getUserToken(t, user.Name, auth_model.AccessTokenScopeWriteOrganization)
		url := fmt.Sprintf("/api/v1/teams/%d/repos/%s", team.ID, targetRepo.FullName())

		req := NewRequest(t, "PUT", url).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusForbidden)
		unittest.AssertNotExistsBean(t, &organization.TeamRepo{TeamID: team.ID, RepoID: targetRepo.ID})

		assert.NoError(t, db.Insert(t.Context(), &organization.TeamRepo{OrgID: org.ID, TeamID: team.ID, RepoID: targetRepo.ID}))

		req = NewRequest(t, "DELETE", url).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusForbidden)
		unittest.AssertExistsAndLoadBean(t, &organization.TeamRepo{TeamID: team.ID, RepoID: targetRepo.ID})

		siteAdmin := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
		token = getUserToken(t, siteAdmin.Name, auth_model.AccessTokenScopeWriteOrganization)
		req = NewRequest(t, "DELETE", url).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)
		unittest.AssertNotExistsBean(t, &organization.TeamRepo{TeamID: team.ID, RepoID: targetRepo.ID})
		req = NewRequest(t, "PUT", url).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)
		unittest.AssertExistsAndLoadBean(t, &organization.TeamRepo{TeamID: team.ID, RepoID: targetRepo.ID})
	})
}

func checkTeamResponse(t *testing.T, testName string, apiTeam *api.Team, name, description string, includesAllRepositories bool, permission api.AccessLevelName, unitsMap map[string]string) {
	t.Run(testName, func(t *testing.T) {
		assert.Equal(t, name, apiTeam.Name, "name")
		assert.Equal(t, description, apiTeam.Description, "description")
		assert.Equal(t, includesAllRepositories, apiTeam.IncludesAllRepositories, "includesAllRepositories")
		assert.Equal(t, permission, apiTeam.Permission, "permission")
		assert.ElementsMatch(t, slices.Collect(maps.Keys(unitsMap)), apiTeam.Units, "unitsMap")
		assert.Equal(t, unitsMap, apiTeam.UnitsMap, "unitsMap")
	})
}

func checkTeamBean(t *testing.T, id int64, name, description string, includesAllRepositories bool, permission api.AccessLevelName, unitsMap map[string]string) {
	team := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: id})
	assert.NoError(t, team.LoadUnits(t.Context()), "LoadUnits")
	apiTeam, err := convert.ToTeam(t.Context(), team)
	assert.NoError(t, err)
	checkTeamResponse(t, fmt.Sprintf("checkTeamBean/%s_%s", name, description), apiTeam, name, description, includesAllRepositories, permission, unitsMap)
}

type TeamSearchResults struct {
	OK   bool        `json:"ok"`
	Data []*api.Team `json:"data"`
}
