// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/lfs"
	"gitea.dev/modules/optional"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/services/namespace"
	org_service "gitea.dev/services/org"
	repo_service "gitea.dev/services/repository"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/xorm/contexts"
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

// groupQueryCounter counts the statements on the group tables, which is the whole cost of path resolution
type groupQueryCounter struct {
	enabled atomic.Bool
	n       atomic.Int64
}

func (c *groupQueryCounter) BeforeProcess(h *contexts.ContextHook) (context.Context, error) {
	if c.enabled.Load() && strings.Contains(h.SQL, "org_group") {
		c.n.Add(1)
	}
	return h.Ctx, nil
}

func (c *groupQueryCounter) AfterProcess(*contexts.ContextHook) error { return nil }

func (c *groupQueryCounter) count(t *testing.T, session *TestSession, path string) int64 {
	c.n.Store(0)
	c.enabled.Store(true)
	defer c.enabled.Store(false)
	session.MakeRequest(t, NewRequest(t, "GET", path), http.StatusOK)
	return c.n.Load()
}

func TestOrgGroupPaths(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})   // private
	repo21 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32}) // public
	require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), repo3, 2))
	require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), repo21, 1))
	namespace.ForgetOwner("org3")
	session := loginUser(t, "user2")
	anon := emptyTestSession(t)

	t.Run("Web", func(t *testing.T) {
		resp := session.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/Backend/repo3"), http.StatusOK)
		assert.Contains(t, resp.Body.String(), `href="/org3/platform/Backend/repo3/issues"`)
		resp = session.MakeRequest(t, NewRequest(t, "GET", "/org3/repo3/issues"), http.StatusOK)
		assert.Contains(t, resp.Body.String(), `href="/org3/repo3/issues"`, "the alias is served with alias links")
		anon.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/repo21"), http.StatusOK)
		anon.MakeRequest(t, NewRequest(t, "GET", "/org3/repo21"), http.StatusOK)
		session.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1"), http.StatusOK)
		resp = session.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/Backend/repo3.wiki"), http.StatusSeeOther)
		assert.Equal(t, "/org3/platform/Backend/repo3/wiki", test.RedirectURL(resp))
	})

	t.Run("NonCanonical", func(t *testing.T) {
		resp := session.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/repo3/issues?state=closed"), http.StatusTemporaryRedirect)
		assert.Equal(t, "/org3/platform/Backend/repo3/issues?state=closed", test.RedirectURL(resp))
		resp = anon.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/Backend/repo21"), http.StatusTemporaryRedirect)
		assert.Equal(t, "/org3/platform/repo21", test.RedirectURL(resp))
		anon.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/repo3"), http.StatusNotFound)
		anon.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/Backend/repo3"), http.StatusNotFound)
	})

	t.Run("RenamedGroup", func(t *testing.T) {
		platform := unittest.AssertExistsAndLoadBean(t, &organization.Group{ID: 1})
		require.NoError(t, org_service.UpdateGroup(t.Context(), platform, org_service.UpdateGroupOptions{Name: optional.Some("plat")}))
		resp := session.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/Backend/repo3"), http.StatusTemporaryRedirect)
		assert.Equal(t, "/org3/plat/Backend/repo3", test.RedirectURL(resp))
		anon.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/Backend/repo3"), http.StatusNotFound)
		MakeRequest(t, NewRequest(t, "GET", "/org3/platform/Backend/repo3.git/info/refs?service=git-upload-pack").AddBasicAuth("user2"), http.StatusOK)
		resp = session.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/Backend/repo3.rss"), http.StatusTemporaryRedirect)
		assert.Equal(t, "/org3/plat/Backend/repo3.rss", test.RedirectURL(resp))
	})

	t.Run("HiddenGroup", func(t *testing.T) {
		repo5 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5}) // private
		require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), repo5, 3))
		session.MakeRequest(t, NewRequest(t, "GET", "/org3/secret/repo5"), http.StatusOK)
		for _, p := range []string{"/org3/secret/repo21", "/org3/nosuch/repo21", "/org3/secret/repo21.git/info/refs?service=git-upload-pack", "/org3/nosuch/repo21.git/info/refs?service=git-upload-pack"} {
			anon.MakeRequest(t, NewRequest(t, "GET", p), http.StatusNotFound)
		}
		session.MakeRequest(t, NewRequest(t, "GET", "/org3/secret/repo21"), http.StatusNotFound) // a private path only leads to its own repositories

		org3 := unittest.AssertExistsAndLoadBean(t, &organization.Organization{ID: 3})
		child, err := org_service.CreateGroup(t.Context(), org3, org_service.CreateGroupOptions{ParentID: 3, Name: "child", Visibility: api.VisibleTypePrivate})
		require.NoError(t, err)
		require.NoError(t, org_service.MoveGroup(t.Context(), child, 0))
		require.NoError(t, org_service.UpdateGroup(t.Context(), child, org_service.UpdateGroupOptions{Visibility: optional.Some(api.VisibleTypePublic)}))
		require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32}), child.ID)) // public
		anon.MakeRequest(t, NewRequest(t, "GET", "/org3/child/repo21"), http.StatusOK)
		anon.MakeRequest(t, NewRequest(t, "GET", "/org3/secret/child/repo21"), http.StatusNotFound) // the old path must not reveal the private former parent
	})

	t.Run("GitAndLFS", func(t *testing.T) {
		for _, p := range []string{"/org3/plat/Backend/repo3.git", "/org3/repo3.git", "/org3/plat/repo3.git"} {
			MakeRequest(t, NewRequest(t, "GET", p+"/info/refs?service=git-upload-pack").AddBasicAuth("user2"), http.StatusOK)
			req := NewRequestWithJSON(t, "POST", p+"/info/lfs/objects/batch", lfs.BatchRequest{Operation: "download"}).
				SetHeader("Accept", lfs.MediaType).AddBasicAuth("user2")
			MakeRequest(t, req, http.StatusOK)
		}
		MakeRequest(t, NewRequest(t, "GET", "/org3/plat/Backend/repo3.git/info/refs?service=git-upload-pack"), http.StatusUnauthorized)
	})

	t.Run("RenamedRepo", func(t *testing.T) {
		repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
		require.NoError(t, repo_service.ChangeRepositoryName(t.Context(), unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}), repo3, "repo3-new"))
		resp := MakeRequest(t, NewRequest(t, "GET", "/org3/plat/Backend/repo3.git/info/refs?service=git-upload-pack").AddBasicAuth("user2"), http.StatusMovedPermanently)
		assert.Equal(t, "/org3/repo3-new/info/refs?service=git-upload-pack", test.RedirectURL(resp), "the rename redirect uses the flat alias, like flat paths")
	})

	t.Run("QueryBudget", func(t *testing.T) {
		counter := &groupQueryCounter{}
		db.GetXORMEngineForTesting().AddHook(counter)
		session.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1"), http.StatusOK)
		assert.Zero(t, counter.count(t, session, "/user2/repo1"), "an owner without groups costs nothing once cached")
		namespace.ForgetOwner("user2")
		assert.EqualValues(t, 1, counter.count(t, session, "/user2/repo1"), "a cache miss costs one EXISTS")
		assert.EqualValues(t, 1, counter.count(t, session, "/org3/repo21"), "an alias on an owner with groups costs one candidate query")
		assert.EqualValues(t, 1, counter.count(t, session, "/org3/child/repo21"), "a grouped path costs one candidate query")
	})
}
