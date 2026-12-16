// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	auth_model "gitea.dev/models/auth"
	issues_model "gitea.dev/models/issues"
	org_model "gitea.dev/models/organization"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	unit_model "gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIUpdateOrgAvatar(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	session := loginUser(t, "user1")

	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteOrganization)

	// Test what happens if you use a valid image
	avatar, err := os.ReadFile(filepath.Join(setting.GetGiteaTestSourceRoot(), "tests/integration/avatar.png"))
	assert.NoError(t, err)
	if err != nil {
		assert.FailNow(t, "Unable to open avatar.png")
	}

	for _, testCase := range []struct {
		image  string
		status int
	}{
		{base64.StdEncoding.EncodeToString(avatar), http.StatusNoContent},
		// Test what happens if you don't have a valid Base64 string
		{"Invalid", http.StatusBadRequest},
		// Test what happens if you use a file that is not an image
		{base64.StdEncoding.EncodeToString([]byte("This is not an image")), http.StatusInternalServerError},
	} {
		req := NewRequestWithJSON(t, "POST", "/api/v1/orgs/org3/avatar", &api.UpdateUserAvatarOption{
			Image: testCase.image,
		}).AddTokenAuth(token)
		MakeRequest(t, req, testCase.status)
	}
}

func TestAPIDeleteOrgAvatar(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	session := loginUser(t, "user1")

	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteOrganization)

	req := NewRequest(t, "DELETE", "/api/v1/orgs/org3/avatar").
		AddTokenAuth(token)
	MakeRequest(t, req, http.StatusNoContent)
}

func TestAPIOrg(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	// TestAPIOrgLabelsVisibility ensures the organization label read endpoints honor
	// the organization visibility: labels of a private org must not be disclosed to
	// users who cannot see the org (GHSA: unauthorized access to private org labels).
	t.Run("LabelsVisibility", func(t *testing.T) {
		// privated_org (id 23) is a private organization; user5 is its only member.
		privateOrg := unittest.AssertExistsAndLoadBean(t, &org_model.Organization{ID: 23})
		label := &issues_model.Label{OrgID: privateOrg.ID, Name: "internal-label", Color: "#aabbcc", Description: "private organization label"}
		require.NoError(t, issues_model.NewLabel(t.Context(), label))

		listURL := fmt.Sprintf("/api/v1/orgs/%s/labels", privateOrg.Name)
		getURL := fmt.Sprintf("/api/v1/orgs/%s/labels/%d", privateOrg.Name, label.ID)

		t.Run("NonMemberDenied", func(t *testing.T) {
			// user2 is not a member of the private org and must not see its labels.
			token := getUserToken(t, "user2", auth_model.AccessTokenScopeReadOrganization)
			MakeRequest(t, NewRequest(t, "GET", listURL).AddTokenAuth(token), http.StatusNotFound)
			MakeRequest(t, NewRequest(t, "GET", getURL).AddTokenAuth(token), http.StatusNotFound)
		})

		t.Run("AnonymousDenied", func(t *testing.T) {
			MakeRequest(t, NewRequest(t, "GET", listURL), http.StatusNotFound)
			MakeRequest(t, NewRequest(t, "GET", getURL), http.StatusNotFound)
		})

		t.Run("MemberAllowed", func(t *testing.T) {
			token := getUserToken(t, "user5", auth_model.AccessTokenScopeReadOrganization)
			resp := MakeRequest(t, NewRequest(t, "GET", listURL).AddTokenAuth(token), http.StatusOK)
			labels := DecodeJSON(t, resp, &[]*api.Label{})
			assert.Len(t, *labels, 1)
			MakeRequest(t, NewRequest(t, "GET", getURL).AddTokenAuth(token), http.StatusOK)
		})

		t.Run("SiteAdminAllowed", func(t *testing.T) {
			token := getUserToken(t, "user1", auth_model.AccessTokenScopeReadOrganization)
			MakeRequest(t, NewRequest(t, "GET", listURL).AddTokenAuth(token), http.StatusOK)
			MakeRequest(t, NewRequest(t, "GET", getURL).AddTokenAuth(token), http.StatusOK)
		})

		t.Run("PublicOrgStillReadable", func(t *testing.T) {
			// org3 (id 3) is a public org with labels; non-members may read them.
			token := getUserToken(t, "user2", auth_model.AccessTokenScopeReadOrganization)
			MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs/org3/labels").AddTokenAuth(token), http.StatusOK)
		})
	})

	t.Run("PrivateMembersNotLeaked", func(t *testing.T) {
		// privated_org (org 23) has private visibility and a single member, user5
		const orgName = "privated_org"
		const memberName = "user5"

		// member publicizes their own membership inside the private org
		memberSession := loginUser(t, memberName)
		memberToken := getTokenForLoggedInUser(t, memberSession, auth_model.AccessTokenScopeWriteOrganization)
		req := NewRequest(t, "PUT", "/api/v1/orgs/"+orgName+"/public_members/"+memberName).AddTokenAuth(memberToken)
		MakeRequest(t, req, http.StatusNoContent)

		// an outsider must not be able to learn about the membership of a private org
		outsiderSession := loginUser(t, "user2")
		outsiderToken := getTokenForLoggedInUser(t, outsiderSession, auth_model.AccessTokenScopeReadOrganization)
		req = NewRequest(t, "GET", "/api/v1/orgs/"+orgName+"/public_members/"+memberName).AddTokenAuth(outsiderToken)
		MakeRequest(t, req, http.StatusNotFound)
		req = NewRequest(t, "GET", "/api/v1/orgs/"+orgName+"/public_members").AddTokenAuth(outsiderToken)
		MakeRequest(t, req, http.StatusNotFound)
		// the full member list of a private org must not be enumerable by an outsider either
		req = NewRequest(t, "GET", "/api/v1/orgs/"+orgName+"/members").AddTokenAuth(outsiderToken)
		MakeRequest(t, req, http.StatusNotFound)

		// the member can still see the public membership of their own org
		req = NewRequest(t, "GET", "/api/v1/orgs/"+orgName+"/public_members/"+memberName).AddTokenAuth(memberToken)
		MakeRequest(t, req, http.StatusNoContent)
		// and the member can still list the org's members
		req = NewRequest(t, "GET", "/api/v1/orgs/"+orgName+"/members").AddTokenAuth(memberToken)
		MakeRequest(t, req, http.StatusOK)
	})

	t.Run("General", testAPIOrgGeneral)
	t.Run("CreateAndRename", testAPIOrgCreateRename)
	t.Run("DeleteOrgRepos", testAPIDeleteOrgRepos)
}

func testAPIOrgCreateRename(t *testing.T) {
	token := getUserToken(t, "user1", auth_model.AccessTokenScopeWriteOrganization)

	org := api.CreateOrgOption{
		UserName:    "user1_org",
		FullName:    "User1's organization",
		Description: "This organization created by user1",
		Website:     "https://try.gitea.io",
		Location:    "Shanghai",
		Visibility:  "limited",
	}
	req := NewRequestWithJSON(t, "POST", "/api/v1/orgs", &org).AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusCreated)

	apiOrg := DecodeJSON(t, resp, &api.Organization{})

	assert.Equal(t, org.UserName, apiOrg.Name)
	assert.Equal(t, org.FullName, apiOrg.FullName)
	assert.Equal(t, org.Description, apiOrg.Description)
	assert.Equal(t, org.Website, apiOrg.Website)
	assert.Equal(t, org.Location, apiOrg.Location)
	assert.Equal(t, org.Visibility, apiOrg.Visibility)

	unittest.AssertExistsAndLoadBean(t, &user_model.User{
		Name:      org.UserName,
		LowerName: strings.ToLower(org.UserName),
		FullName:  org.FullName,
	})

	// check org name
	req = NewRequestf(t, "GET", "/api/v1/orgs/%s", org.UserName).AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusOK)
	apiOrg = DecodeJSON(t, resp, &api.Organization{})
	assert.Equal(t, org.UserName, apiOrg.Name)

	t.Run("CheckPermission", func(t *testing.T) {
		// Check owner team permission
		ownerTeam, _ := org_model.GetOwnerTeam(t.Context(), apiOrg.ID)
		for _, ut := range unit_model.AllRepoUnitTypes {
			up := perm.AccessModeOwner
			if ut == unit_model.TypeExternalTracker || ut == unit_model.TypeExternalWiki {
				up = perm.AccessModeRead
			}
			unittest.AssertExistsAndLoadBean(t, &org_model.TeamUnit{
				OrgID:      apiOrg.ID,
				TeamID:     ownerTeam.ID,
				Type:       ut,
				AccessMode: up,
			})
		}
	})

	t.Run("CheckMembers", func(t *testing.T) {
		req = NewRequestf(t, "GET", "/api/v1/orgs/%s/members", org.UserName).AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)

		// user1 on this org is public
		users := DecodeJSON(t, resp, []*api.User{})
		assert.Len(t, users, 1)
		assert.Equal(t, "user1", users[0].UserName)
	})

	t.Run("RenameOrg", func(t *testing.T) {
		req = NewRequestWithJSON(t, "POST", "/api/v1/orgs/user1_org/rename", &api.RenameOrgOption{
			NewName: "renamed_org",
		}).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)
		unittest.AssertExistsAndLoadBean(t, &org_model.Organization{Name: "renamed_org"})
		org.UserName = "renamed_org" // update the variable so the following tests could still use it
	})

	t.Run("ListRepos", func(t *testing.T) {
		// FIXME: this test is wrong, there is no repository at all, so the for-loop is empty
		req = NewRequestf(t, "GET", "/api/v1/orgs/%s/repos", org.UserName).AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)
		repos := DecodeJSON(t, resp, []*api.Repository{})
		for _, repo := range repos {
			assert.False(t, repo.Private)
		}
	})
}

func testAPIOrgGeneral(t *testing.T) {
	user1Session := loginUser(t, "user1")
	user1Token := getTokenForLoggedInUser(t, user1Session, auth_model.AccessTokenScopeWriteOrganization)

	t.Run("OrgGetAll", func(t *testing.T) {
		miscToken := getTokenForLoggedInUser(t, user1Session, auth_model.AccessTokenScopeReadMisc)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs").AddTokenAuth(miscToken), http.StatusForbidden)

		// accessing with a token will return all orgs
		req := NewRequest(t, "GET", "/api/v1/orgs").AddTokenAuth(user1Token)
		resp := MakeRequest(t, req, http.StatusOK)

		apiOrgList := DecodeJSON(t, resp, []*api.Organization{})
		assert.Len(t, apiOrgList, 13)
		assert.Equal(t, "Limited Org 36", apiOrgList[1].FullName)
		assert.Equal(t, api.VisibilityStringLimited, apiOrgList[1].Visibility)

		resp = MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs?q=limited").AddTokenAuth(user1Token), http.StatusOK)
		assert.Len(t, DecodeJSON(t, resp, []*api.Organization{}), 2)
		resp = MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs?q=%00"), http.StatusOK)
		assert.Empty(t, DecodeJSON(t, resp, []*api.Organization{}))

		publicOnlyToken := getTokenForLoggedInUser(t, user1Session, auth_model.AccessTokenScopeReadOrganization, auth_model.AccessTokenScopePublicOnly)
		resp = MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs").AddTokenAuth(publicOnlyToken), http.StatusOK)
		apiOrgList = DecodeJSON(t, resp, []*api.Organization{})
		assert.Len(t, apiOrgList, 9)
		for _, org := range apiOrgList {
			assert.Equal(t, api.VisibilityStringPublic, org.Visibility)
		}
		assert.Equal(t, "org17@example.com", apiOrgList[0].Email)

		// accessing without a token will return only public orgs, without their email addresses
		req = NewRequest(t, "GET", "/api/v1/orgs")
		resp = MakeRequest(t, req, http.StatusOK)

		apiOrgList = DecodeJSON(t, resp, []*api.Organization{})
		assert.Len(t, apiOrgList, 9)
		assert.Equal(t, "org 17", apiOrgList[0].FullName)
		assert.Equal(t, api.VisibilityStringPublic, apiOrgList[0].Visibility)
		for _, org := range apiOrgList {
			assert.Empty(t, org.Email)
		}
		resp = MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs/org17"), http.StatusOK)
		assert.Empty(t, DecodeJSON(t, resp, &api.Organization{}).Email)
	})

	t.Run("OrgEdit", func(t *testing.T) {
		org3 := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "org3"})
		assert.NotEqual(t, api.VisibleTypeLimited, org3.Visibility)

		org3Edit := api.EditOrgOption{
			FullName:    new("new full name"),
			Description: new("new description"),
			Website:     new("https://org3-new-website.example.com"),
			Location:    new("new location"),
			Visibility:  new(api.VisibilityStringLimited),
			Email:       new("org3-new-email@example.com"),
		}
		req := NewRequestWithJSON(t, "PATCH", "/api/v1/orgs/org3", &org3Edit).AddTokenAuth(user1Token)
		resp := MakeRequest(t, req, http.StatusOK)
		apiOrg := DecodeJSON(t, resp, &api.Organization{})

		assert.Equal(t, "org3", apiOrg.Name)
		assert.Equal(t, *org3Edit.FullName, apiOrg.FullName)
		assert.Equal(t, *org3Edit.Description, apiOrg.Description)
		assert.Equal(t, *org3Edit.Website, apiOrg.Website)
		assert.Equal(t, *org3Edit.Location, apiOrg.Location)
		assert.Equal(t, *org3Edit.Visibility, apiOrg.Visibility)
		assert.Equal(t, *org3Edit.Email, apiOrg.Email)
		org3 = unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "org3"})
		assert.Equal(t, api.VisibleTypeLimited, org3.Visibility)

		// empty email can clear the email, nil fields won't change the settings
		req = NewRequestWithJSON(t, "PATCH", "/api/v1/orgs/org3", &api.EditOrgOption{
			Email: new(""),
		}).AddTokenAuth(user1Token)
		resp = MakeRequest(t, req, http.StatusOK)
		apiOrg = DecodeJSON(t, resp, &api.Organization{})
		assert.Equal(t, *org3Edit.FullName, apiOrg.FullName)
		assert.Equal(t, *org3Edit.Visibility, apiOrg.Visibility)
		assert.Empty(t, apiOrg.Email)
	})

	t.Run("OrgEditInvalidVisibility", func(t *testing.T) {
		org := api.EditOrgOption{
			Visibility: new(api.VisibilityString("invalid-visibility")),
		}
		req := NewRequestWithJSON(t, "PATCH", "/api/v1/orgs/org3", &org).AddTokenAuth(user1Token)
		MakeRequest(t, req, http.StatusUnprocessableEntity)
	})

	t.Run("OrgDeny", func(t *testing.T) {
		defer test.MockVariableValue(&setting.Service.RequireSignInViewStrict, true)()

		orgName := "user1_org"
		req := NewRequestf(t, "GET", "/api/v1/orgs/%s", orgName)
		MakeRequest(t, req, http.StatusNotFound)

		req = NewRequestf(t, "GET", "/api/v1/orgs/%s/repos", orgName)
		MakeRequest(t, req, http.StatusNotFound)

		req = NewRequestf(t, "GET", "/api/v1/orgs/%s/members", orgName)
		MakeRequest(t, req, http.StatusNotFound)
	})

	t.Run("OrgSearchEmptyTeam", func(t *testing.T) {
		orgName := "org_with_empty_team"
		// create org
		req := NewRequestWithJSON(t, "POST", "/api/v1/orgs", &api.CreateOrgOption{
			UserName: orgName,
		}).AddTokenAuth(user1Token)
		MakeRequest(t, req, http.StatusCreated)

		// create team with no member
		req = NewRequestWithJSON(t, "POST", fmt.Sprintf("/api/v1/orgs/%s/teams", orgName), &api.CreateTeamOption{
			Name:                    "Empty",
			IncludesAllRepositories: true,
			Permission:              "read",
			Units:                   []string{"repo.code", "repo.issues", "repo.ext_issues", "repo.wiki", "repo.pulls"},
		}).AddTokenAuth(user1Token)
		MakeRequest(t, req, http.StatusCreated)

		// case-insensitive search for teams that have no members
		req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/orgs/%s/teams/search?q=%s", orgName, "empty")).
			AddTokenAuth(user1Token)
		resp := MakeRequest(t, req, http.StatusOK)
		data := DecodeJSON(t, resp, &struct {
			Ok   bool
			Data []*api.Team
		}{})
		assert.True(t, data.Ok)
		if assert.Len(t, data.Data, 1) {
			assert.Equal(t, "Empty", data.Data[0].Name)
		}
	})

	t.Run("User2ChangeStatus", func(t *testing.T) {
		user2Session := loginUser(t, "user2")
		user2Token := getTokenForLoggedInUser(t, user2Session, auth_model.AccessTokenScopeWriteOrganization)

		req := NewRequest(t, "PUT", "/api/v1/orgs/org3/public_members/user2").AddTokenAuth(user2Token)
		MakeRequest(t, req, http.StatusNoContent)
		req = NewRequest(t, "DELETE", "/api/v1/orgs/org3/public_members/user2").AddTokenAuth(user2Token)
		MakeRequest(t, req, http.StatusNoContent)

		// non admin but org owner could also change other member's status
		user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "user2"})
		require.False(t, user2.IsAdmin)
		req = NewRequest(t, "PUT", "/api/v1/orgs/org3/public_members/user1").AddTokenAuth(user2Token)
		MakeRequest(t, req, http.StatusNoContent)
		req = NewRequest(t, "DELETE", "/api/v1/orgs/org3/public_members/user1").AddTokenAuth(user2Token)
		MakeRequest(t, req, http.StatusNoContent)
	})

	t.Run("User4ChangeStatus", func(t *testing.T) {
		user4Session := loginUser(t, "user4")
		user4Token := getTokenForLoggedInUser(t, user4Session, auth_model.AccessTokenScopeWriteOrganization)

		// user4 is a normal team member, they could change their own status
		req := NewRequest(t, "PUT", "/api/v1/orgs/org3/public_members/user4").AddTokenAuth(user4Token)
		MakeRequest(t, req, http.StatusNoContent)
		req = NewRequest(t, "DELETE", "/api/v1/orgs/org3/public_members/user4").AddTokenAuth(user4Token)
		MakeRequest(t, req, http.StatusNoContent)
		req = NewRequest(t, "PUT", "/api/v1/orgs/org3/public_members/user1").AddTokenAuth(user4Token)
		MakeRequest(t, req, http.StatusForbidden)
		req = NewRequest(t, "DELETE", "/api/v1/orgs/org3/public_members/user1").AddTokenAuth(user4Token)
		MakeRequest(t, req, http.StatusForbidden)
	})
}

func testAPIDeleteOrgRepos(t *testing.T) {
	org3 := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "org3"})
	orgRepos, err := repo_model.GetOrgRepositories(t.Context(), org3.ID)
	require.NoError(t, err)
	assert.NotEmpty(t, orgRepos) // this org contains repositories, so we can test the deletion of all org repos

	t.Run("NoPermission", func(t *testing.T) {
		nonOwnerSession := loginUser(t, "user4")
		nonOwnerToken := getTokenForLoggedInUser(t, nonOwnerSession, auth_model.AccessTokenScopeWriteOrganization)
		req := NewRequest(t, "DELETE", "/api/v1/orgs/org3/repos").AddTokenAuth(nonOwnerToken)
		MakeRequest(t, req, http.StatusForbidden)
	})

	t.Run("DeleteAllOrgRepos", func(t *testing.T) {
		session := loginUser(t, "user1")
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteOrganization, auth_model.AccessTokenScopeWriteRepository)
		req := NewRequest(t, "DELETE", fmt.Sprintf("/api/v1/orgs/%s/repos", org3.Name)).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusAccepted)

		assert.Eventually(t, func() bool {
			repos, err := repo_model.GetOrgRepositories(t.Context(), org3.ID)
			require.NoError(t, err)
			return len(repos) == 0
		}, 2*time.Second, 50*time.Millisecond)

		req = NewRequest(t, "DELETE", fmt.Sprintf("/api/v1/orgs/%s/repos", org3.Name)).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent) // The org contains no repositories, so the API should return StatusNoContent
	})
}
