// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	auth_model "gitea.dev/models/auth"
	repo_model "gitea.dev/models/repo"
	api "gitea.dev/modules/structs"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArchivedOrg(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	session := loginUser(t, "user2")
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteOrganization,
		auth_model.AccessTokenScopeWriteRepository, auth_model.AccessTokenScopeWriteIssue)
	pkgURL := "/api/packages/org3/generic/pkg/1.0.0/file.bin"
	MakeRequest(t, NewRequestWithBody(t, "PUT", pkgURL, strings.NewReader("a")).AddBasicAuth("user2"), http.StatusCreated)
	req := NewRequestWithJSON(t, "POST", "/api/v1/orgs/org3/hooks", &api.CreateHookOption{
		Type: "gitea", Config: api.CreateHookOptionConfig{"url": "http://example.com", "content_type": "json"},
	}).AddTokenAuth(token)
	hookID := strconv.FormatInt(DecodeJSON(t, MakeRequest(t, req, http.StatusCreated), &api.Hook{}).ID, 10)

	getPage := func(url string) *HTMLDoc {
		return NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", url), http.StatusOK).Body)
	}
	postArchive := func(orgName string, status int) string {
		req := NewRequestWithValues(t, "POST", "/org/org3/settings/archive?archive=true", map[string]string{"org_name": orgName})
		return session.MakeRequest(t, req, status).Body.String()
	}

	assert.True(t, getPage("/org/org3/settings").Find(`[data-modal="#archive-org-modal"]`).HasClass("disabled"))
	assert.Contains(t, postArchive("org3", http.StatusUnprocessableEntity), "This organization has mirror repositories (repo5).")
	require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(t.Context(), &repo_model.Repository{ID: 5}, "is_mirror"))
	postArchive("other", http.StatusBadRequest)
	postArchive("org3", http.StatusOK)

	org := DecodeJSON(t, MakeRequest(t, NewRequest(t, "GET", "/api/v1/orgs/org3").AddTokenAuth(token), http.StatusOK), &api.Organization{})
	assert.True(t, org.Archived)
	assert.NotNil(t, org.ArchivedAt)

	t.Run("API", func(t *testing.T) {
		for _, req := range []*RequestWrapper{
			NewRequestWithJSON(t, "PATCH", "/api/v1/orgs/org3", &api.EditOrgOption{Archived: new(true), Description: new("changed")}),
			NewRequestWithJSON(t, "POST", "/api/v1/orgs/org3/projects", &api.CreateProjectOption{Title: "new"}),
			NewRequestWithJSON(t, "POST", "/api/v1/orgs/org3/labels", &api.CreateLabelOption{Name: "l", Color: "#123456"}),
			NewRequest(t, "DELETE", "/api/v1/orgs/org3/hooks/"+hookID),
			NewRequest(t, "DELETE", "/api/v1/orgs/org3/avatar"),
			NewRequestWithJSON(t, "PUT", "/api/v1/orgs/org3/actions/secrets/S", &api.CreateOrUpdateSecretOption{Data: "x"}),
			NewRequestWithJSON(t, "POST", "/api/v1/orgs/org3/actions/runner-groups", &api.CreateActionRunnerGroupOption{Name: "g"}),
			NewRequest(t, "PUT", "/api/v1/orgs/org3/actions/scoped-workflows/sources/repo3"),
			NewRequest(t, "POST", "/api/v1/orgs/org3/managed-ssh-key/regenerate"),
		} {
			MakeRequest(t, req.AddTokenAuth(token), http.StatusLocked)
		}
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/orgs/org3", &api.EditOrgOption{Visibility: new(api.VisibilityString("limited"))}).AddTokenAuth(token), http.StatusOK)
		MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/repos/user2/repo1/transfer", &api.TransferRepoOption{NewOwner: "org3"}).AddTokenAuth(token), http.StatusForbidden)
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/org3/repo3", &api.EditRepoOption{Archived: new(false)}).AddTokenAuth(token), http.StatusForbidden)

		MakeRequest(t, NewRequest(t, "DELETE", pkgURL).AddBasicAuth("user1"), http.StatusUnauthorized)
		MakeRequest(t, NewRequest(t, "GET", pkgURL).AddBasicAuth("user2"), http.StatusOK)
	})

	t.Run("Web", func(t *testing.T) {
		for _, url := range []string{
			"/org/org3/settings",
			"/org/org3/settings/avatar/delete",
			"/org/org3/settings/labels/new",
			"/org/org3/settings/hooks/delete",
			"/org/org3/settings/managed_ssh_key/regenerate",
			"/org/org3/settings/actions/secrets",
			"/org/org3/settings/packages/rules/add",
			"/org3/-/projects/new",
		} {
			session.MakeRequest(t, NewRequest(t, "POST", url), http.StatusForbidden)
		}

		for _, url := range []string{
			"/org/org3/settings",
			"/org/org3/settings/labels",
			"/org/org3/settings/hooks",
			"/org/org3/settings/hooks/" + hookID,
			"/org/org3/settings/applications",
			"/org/org3/settings/managed_ssh_key",
			"/org/org3/settings/packages",
			"/org/org3/settings/packages/rules/add",
			"/org/org3/settings/actions/general",
			"/org/org3/settings/actions/secrets",
			"/org/org3/settings/actions/runners/34347",
		} {
			assert.NotZero(t, getPage(url).Find("fieldset[disabled]").Length(), url)
		}

		home := getPage("/org3")
		assert.Contains(t, home.Find(".ui.warning.message").Text(), "This organization was archived on")
		assert.Zero(t, home.Find(`a[href*="/repo/create?org="]`).Length())
		assert.Zero(t, getPage("/org3/-/projects").Find(`a[href$="/projects/new"]`).Length())
		assert.True(t, getPage("/org3/repo3/settings").Find(`[data-modal="#archive-repo-modal"]`).HasClass("disabled"))
	})

	req = NewRequestWithJSON(t, "PATCH", "/api/v1/orgs/org3", &api.EditOrgOption{Archived: new(false), Description: new("changed")}).AddTokenAuth(token)
	org = DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.Organization{})
	assert.False(t, org.Archived)
	assert.Nil(t, org.ArchivedAt)
	assert.Equal(t, "changed", org.Description)
}
