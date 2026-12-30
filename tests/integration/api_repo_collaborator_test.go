// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/services/mailer"
	sender_service "gitea.dev/services/mailer/sender"
	org_service "gitea.dev/services/org"
	repo_service "gitea.dev/services/repository"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIRepoCollaboratorPermission(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	repo2Owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo2.OwnerID})

	user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
	user5 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
	user10 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 10})
	user11 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 11})
	user34 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 34})

	testCtx := NewAPITestContext(t, repo2Owner.Name, repo2.Name, auth_model.AccessTokenScopeWriteRepository)

	var mailedTo []string
	defer test.MockVariableValue(&mailer.SendAsync, func(msgs ...*sender_service.Message) {
		for _, msg := range msgs {
			mailedTo = append(mailedTo, msg.To)
		}
	})()

	t.Run("RepoOwnerShouldBeOwner", func(t *testing.T) {
		req := NewRequestf(t, "GET", "/api/v1/repos/%s/%s/collaborators/%s/permission", repo2Owner.Name, repo2.Name, repo2Owner.Name).
			AddTokenAuth(testCtx.Token)
		resp := MakeRequest(t, req, http.StatusOK)

		repoPermission := DecodeJSON(t, resp, &api.RepoCollaboratorPermission{})

		assert.Equal(t, api.AccessLevelNameOwner, repoPermission.Permission)
	})

	for _, testCase := range []struct {
		name       string
		mode       perm.AccessMode
		permission api.AccessLevelName
	}{
		{"Read", perm.AccessModeRead, api.AccessLevelNameRead},
		{"Write", perm.AccessModeWrite, api.AccessLevelNameWrite},
		{"Admin", perm.AccessModeAdmin, api.AccessLevelNameAdmin},
	} {
		t.Run("CollaboratorWith"+testCase.name+"Access", func(t *testing.T) {
			t.Run("AddUserAsCollaboratorWith"+testCase.name+"Access", doAPIAddCollaborator(testCtx, user4.Name, testCase.mode))

			req := NewRequestf(t, "GET", "/api/v1/repos/%s/%s/collaborators/%s/permission", repo2Owner.Name, repo2.Name, user4.Name).
				AddTokenAuth(testCtx.Token)
			resp := MakeRequest(t, req, http.StatusOK)

			repoPermission := DecodeJSON(t, resp, &api.RepoCollaboratorPermission{})

			assert.Equal(t, testCase.permission, repoPermission.Permission)
		})
	}
	assert.Equal(t, []string{user4.EmailTo()}, mailedTo) // later PUTs only change the permission

	t.Run("CollaboratorNotFound", func(t *testing.T) {
		req := NewRequestf(t, "GET", "/api/v1/repos/%s/%s/collaborators/%s/permission", repo2Owner.Name, repo2.Name, "non-existent-user").
			AddTokenAuth(testCtx.Token)
		MakeRequest(t, req, http.StatusNotFound)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user2/repo2/collaborators/user31/permission").AddTokenAuth(testCtx.Token), http.StatusNotFound)
	})

	t.Run("CollaboratorBlocked", func(t *testing.T) {
		ctx := NewAPITestContext(t, repo2Owner.Name, repo2.Name, auth_model.AccessTokenScopeWriteRepository)
		ctx.ExpectedCode = http.StatusForbidden
		doAPIAddCollaborator(ctx, user34.Name, perm.AccessModeAdmin)(t)
	})

	for _, readOwnPermission := range []bool{true, false} {
		t.Run("CollaboratorCanQueryItsPermissions", func(t *testing.T) {
			t.Run("AddUserAsCollaboratorWithReadAccess", doAPIAddCollaborator(testCtx, user5.Name, perm.AccessModeRead))

			_session := loginUser(t, user5.Name)
			_testCtx := NewAPITestContext(t, user5.Name, repo2.Name, auth_model.AccessTokenScopeReadRepository)

			req := NewRequestf(t, "GET", "/api/v1/repos/%s/%s/collaborators/%s/permission", repo2Owner.Name, repo2.Name, user5.Name).
				AddTokenAuth(_testCtx.Token)
			resp := _session.MakeRequest(t, req, http.StatusOK)

			repoPermission := DecodeJSON(t, resp, &api.RepoCollaboratorPermission{})

			assert.Equal(t, api.AccessLevelNameRead, repoPermission.Permission)

			if readOwnPermission {
				t.Run("CollaboratorCanReadOwnPermission", func(t *testing.T) {
					session := loginUser(t, user5.Name)
					token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadRepository)

					req = NewRequestf(t, "GET", "/api/v1/repos/%s/%s/collaborators/%s/permission", repo2Owner.Name, repo2.Name, user5.Name).AddTokenAuth(token)
					resp = MakeRequest(t, req, http.StatusOK)

					repoCollPerm := DecodeJSON(t, resp, &api.RepoCollaboratorPermission{})

					assert.Equal(t, api.AccessLevelNameRead, repoCollPerm.Permission)
				})
			}
		})
	}

	t.Run("RepoAdminCanQueryACollaboratorsPermissions", func(t *testing.T) {
		t.Run("AddUserAsCollaboratorWithAdminAccess", doAPIAddCollaborator(testCtx, user10.Name, perm.AccessModeAdmin))
		t.Run("AddUserAsCollaboratorWithReadAccess", doAPIAddCollaborator(testCtx, user11.Name, perm.AccessModeRead))

		_session := loginUser(t, user10.Name)
		_testCtx := NewAPITestContext(t, user10.Name, repo2.Name, auth_model.AccessTokenScopeReadRepository)

		req := NewRequestf(t, "GET", "/api/v1/repos/%s/%s/collaborators/%s/permission", repo2Owner.Name, repo2.Name, user11.Name).
			AddTokenAuth(_testCtx.Token)
		resp := _session.MakeRequest(t, req, http.StatusOK)

		repoPermission := DecodeJSON(t, resp, &api.RepoCollaboratorPermission{})

		assert.Equal(t, api.AccessLevelNameRead, repoPermission.Permission)

		req = NewRequestf(t, "GET", "/api/v1/repos/%s/%s/collaborators/%s/permission", repo2Owner.Name, repo2.Name, repo2Owner.Name).
			AddTokenAuth(_testCtx.Token)
		repoPermission = DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.RepoCollaboratorPermission{})
		assert.Equal(t, repo2Owner.Name, repoPermission.User.UserName)
		assert.Empty(t, repoPermission.User.LoginName)
	})
}

func TestAPIRepositoryDelete(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	t.Run("AdminNoPermToDeleteRepo", func(t *testing.T) {
		owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		org := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 3})
		doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 28})
		teams, err := organization.GetUserOrgTeams(t.Context(), org.ID, doer.ID)
		require.NoError(t, err)
		require.Len(t, teams, 1)

		team := teams[0]
		assert.Equal(t, perm.AccessModeAdmin, team.AccessMode)
		assert.True(t, team.CanCreateOrgRepo)
		token := getUserToken(t, doer.Name, auth_model.AccessTokenScopeWriteRepository)

		unrelatedRepo, err := repo_service.CreateRepository(t.Context(), owner, org, repo_service.CreateRepoOptions{Name: "unrelated-admin-team"})
		require.NoError(t, err)

		targetRepo, err := repo_service.CreateRepository(t.Context(), owner, org, repo_service.CreateRepoOptions{Name: "target-admin-team"})
		require.NoError(t, err)
		require.NoError(t, repo_service.TeamAddRepository(t.Context(), team, targetRepo))

		req := NewRequest(t, "DELETE", "/api/v1/repos/"+unrelatedRepo.FullName()).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusForbidden)
		unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: unrelatedRepo.ID})

		req = NewRequest(t, "DELETE", "/api/v1/repos/"+targetRepo.FullName()).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)
		unittest.AssertNotExistsBean(t, &repo_model.Repository{ID: targetRepo.ID})
	})
}

func TestAPIRepoCollaboratorsPublicOnlyToken(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	limitedUser := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 33})
	require.Equal(t, api.VisibleTypeLimited, limitedUser.Visibility)
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	for _, collaborator := range []*user_model.User{limitedUser, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})} {
		require.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), repo, collaborator, perm.AccessModeWrite))
	}

	for _, list := range []string{"collaborators", "assignees", "reviewers"} {
		getNames := func(scopes ...auth_model.AccessTokenScope) (names []string, total string) {
			resp := MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user2/repo1/"+list).AddTokenAuth(getUserToken(t, "user2", scopes...)), http.StatusOK)
			for _, user := range DecodeJSON(t, resp, []*api.User{}) {
				names = append(names, user.UserName)
			}
			return names, resp.Header().Get("X-Total-Count")
		}
		names, _ := getNames(auth_model.AccessTokenScopeReadRepository)
		assert.Contains(t, names, "user4")
		assert.Contains(t, names, limitedUser.Name)
		names, total := getNames(auth_model.AccessTokenScopeReadRepository, auth_model.AccessTokenScopePublicOnly)
		assert.Contains(t, names, "user4")
		assert.NotContains(t, names, limitedUser.Name)
		if list == "collaborators" {
			assert.Equal(t, "1", total)
		}
	}
}

func TestAPIRepoOrgCollaborators(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	tokenUser2 := getUserToken(t, "user2", auth_model.AccessTokenScopeReadRepository)

	listCollaborators := func(t *testing.T, url, token string) ([]string, string) {
		t.Helper()
		resp := MakeRequest(t, NewRequest(t, "GET", url).AddTokenAuth(token), http.StatusOK)
		users := DecodeJSON(t, resp, []*api.User{})
		names := make([]string, 0, len(users))
		for _, u := range users {
			names = append(names, u.UserName)
		}
		return names, resp.Header().Get("X-Total-Count")
	}

	t.Run("ListOrgRepoCollaboratorsAndAffiliation", func(t *testing.T) {
		// org3/repo3: user2 is direct + Owners + team1, user4 is team1 only, user15/user28 are in unassigned org3 teams
		names, total := listCollaborators(t, "/api/v1/repos/org3/repo3/collaborators", tokenUser2)
		assert.Equal(t, []string{"user2", "user4"}, names)
		assert.Equal(t, "2", total)

		names, total = listCollaborators(t, "/api/v1/repos/org3/repo3/collaborators?affiliation=all", tokenUser2)
		assert.Equal(t, []string{"user2", "user4"}, names)
		assert.Equal(t, "2", total)

		names, total = listCollaborators(t, "/api/v1/repos/org3/repo3/collaborators?affiliation=direct", tokenUser2)
		assert.Equal(t, []string{"user2"}, names)
		assert.Equal(t, "1", total)

		names, total = listCollaborators(t, "/api/v1/repos/org3/repo3/collaborators?affiliation=outside", tokenUser2)
		assert.Empty(t, names)
		assert.Equal(t, "0", total)

		// org3/repo21: user10 is outside direct collaborator, user2 is Owners team, user15 is test_team
		names, total = listCollaborators(t, "/api/v1/repos/org3/repo21/collaborators", tokenUser2)
		assert.Equal(t, []string{"user2", "user10", "user15"}, names)
		assert.Equal(t, "3", total)

		names, total = listCollaborators(t, "/api/v1/repos/org3/repo21/collaborators?affiliation=direct", tokenUser2)
		assert.Equal(t, []string{"user10"}, names)
		assert.Equal(t, "1", total)

		names, total = listCollaborators(t, "/api/v1/repos/org3/repo21/collaborators?affiliation=outside", tokenUser2)
		assert.Equal(t, []string{"user10"}, names)
		assert.Equal(t, "1", total)

		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/org3/repo21/collaborators?affiliation=invalid").AddTokenAuth(tokenUser2), http.StatusUnprocessableEntity)
	})

	t.Run("Pagination", func(t *testing.T) {
		page1, total1 := listCollaborators(t, "/api/v1/repos/org3/repo21/collaborators?page=1&limit=2", tokenUser2)
		assert.Equal(t, []string{"user2", "user10"}, page1)
		assert.Equal(t, "3", total1)

		page2, total2 := listCollaborators(t, "/api/v1/repos/org3/repo21/collaborators?page=2&limit=2", tokenUser2)
		assert.Equal(t, []string{"user15"}, page2)
		assert.Equal(t, "3", total2)
	})

	t.Run("IsCollaboratorIncludesOrgTeamMembers", func(t *testing.T) {
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/org3/repo3/collaborators/user2").AddTokenAuth(tokenUser2), http.StatusNoContent)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/org3/repo3/collaborators/user4").AddTokenAuth(tokenUser2), http.StatusNoContent)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/org3/repo3/collaborators/user15").AddTokenAuth(tokenUser2), http.StatusNotFound)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/org3/repo3/collaborators/user28").AddTokenAuth(tokenUser2), http.StatusNotFound)

		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/org3/repo21/collaborators/user2").AddTokenAuth(tokenUser2), http.StatusNoContent)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/org3/repo21/collaborators/user10").AddTokenAuth(tokenUser2), http.StatusNoContent)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/org3/repo21/collaborators/user15").AddTokenAuth(tokenUser2), http.StatusNoContent)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/org3/repo21/collaborators/user4").AddTokenAuth(tokenUser2), http.StatusNotFound)
	})

	t.Run("UserOwnedRepoAffiliation", func(t *testing.T) {
		repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
		require.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), repo1, user4, perm.AccessModeWrite))

		names, total := listCollaborators(t, "/api/v1/repos/user2/repo1/collaborators", tokenUser2)
		assert.Equal(t, []string{"user4"}, names)
		assert.Equal(t, "1", total)

		names, total = listCollaborators(t, "/api/v1/repos/user2/repo1/collaborators?affiliation=direct", tokenUser2)
		assert.Equal(t, []string{"user4"}, names)
		assert.Equal(t, "1", total)

		names, total = listCollaborators(t, "/api/v1/repos/user2/repo1/collaborators?affiliation=outside", tokenUser2)
		assert.Empty(t, names)
		assert.Equal(t, "0", total)
	})

	t.Run("UnitSpecificTeams", func(t *testing.T) {
		org := unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3})
		repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
		user29 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 29})
		user5 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})

		unitTeam := &organization.Team{OrgID: org.ID, Name: "issues-only", AccessMode: perm.AccessModeNone}
		unitTeam.Units = []*organization.TeamUnit{{OrgID: org.ID, Type: unit.TypeIssues, AccessMode: perm.AccessModeRead}}
		require.NoError(t, org_service.NewTeam(t.Context(), unitTeam))
		require.NoError(t, org_service.AddTeamMember(t.Context(), unitTeam, user29))
		require.NoError(t, repo_service.TeamAddRepository(t.Context(), unitTeam, repo3))

		emptyTeam := &organization.Team{OrgID: org.ID, Name: "no-access", AccessMode: perm.AccessModeNone}
		require.NoError(t, org_service.NewTeam(t.Context(), emptyTeam))
		require.NoError(t, org_service.AddTeamMember(t.Context(), emptyTeam, user5))
		require.NoError(t, repo_service.TeamAddRepository(t.Context(), emptyTeam, repo3))

		names, total := listCollaborators(t, "/api/v1/repos/org3/repo3/collaborators", tokenUser2)
		assert.Equal(t, []string{"user2", "user4", "user29"}, names)
		assert.Equal(t, "3", total)

		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/org3/repo3/collaborators/user29").AddTokenAuth(tokenUser2), http.StatusNoContent)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/org3/repo3/collaborators/user5").AddTokenAuth(tokenUser2), http.StatusNotFound)
	})

	t.Run("PublicOnlyTokenFiltersOrgTeamMembers", func(t *testing.T) {
		team7 := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 7})
		limitedUser := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 33})
		require.Equal(t, api.VisibleTypeLimited, limitedUser.Visibility)
		require.NoError(t, org_service.AddTeamMember(t.Context(), team7, limitedUser))

		names, total := listCollaborators(t, "/api/v1/repos/org3/repo21/collaborators", tokenUser2)
		assert.Contains(t, names, limitedUser.Name)
		assert.Equal(t, "4", total)

		publicToken := getUserToken(t, "user2", auth_model.AccessTokenScopeReadRepository, auth_model.AccessTokenScopePublicOnly)
		names, total = listCollaborators(t, "/api/v1/repos/org3/repo21/collaborators", publicToken)
		assert.NotContains(t, names, limitedUser.Name)
		assert.Equal(t, []string{"user2", "user10", "user15"}, names)
		assert.Equal(t, "3", total)
	})

	t.Run("OutsideAdminCanQueryPrivateTeamMemberPermission", func(t *testing.T) {
		// org19/big_test_public_mirror_6 (id=27) has private user31 in Owners team (team 6)
		repo27 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 27})
		user10 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 10})
		require.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), repo27, user10, perm.AccessModeAdmin))

		tokenUser10 := getUserToken(t, user10.Name, auth_model.AccessTokenScopeReadRepository)
		resp := MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/"+repo27.FullName()+"/collaborators/user31/permission").AddTokenAuth(tokenUser10), http.StatusOK)
		repoPerm := DecodeJSON(t, resp, &api.RepoCollaboratorPermission{})
		assert.Equal(t, api.AccessLevelNameOwner, repoPerm.Permission)
	})
}
