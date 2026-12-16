// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	deploykey_model "gitea.dev/models/deploykey"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/lfs"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/private"
	"gitea.dev/modules/references"
	"gitea.dev/modules/setting"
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
	// path resolution reads groups without teams; team queries that also check for groups are not routing costs
	if c.enabled.Load() && strings.Contains(h.SQL, "org_group") && !strings.Contains(h.SQL, "team") {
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
		anon.MakeRequest(t, NewRequest(t, "GET", "/org3/secret/repo5.wiki"), http.StatusNotFound)
		anon.MakeRequest(t, NewRequest(t, "GET", "/org3/nosuch/repo5.wiki"), http.StatusNotFound)
		session.MakeRequest(t, NewRequest(t, "GET", "/org3/secret/repo5.wiki"), http.StatusSeeOther)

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

func TestOrgGroupSSHGoGetAndReferences(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})   // private
		repo21 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32}) // public
		require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), repo3, 2))
		require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), repo21, 1))
		namespace.ForgetOwner("org3")
		session := loginUser(t, "user2")

		t.Run("SSH", func(t *testing.T) {
			apiCtx := NewAPITestContext(t, "user2", "repo1", auth_model.AccessTokenScopeWriteUser)
			withKeyFile(t, "org-group-key", func(keyFile string) {
				t.Run("CreateUserKey", doAPICreateUserKey(apiCtx, "org-group-key", keyFile))

				dstPath := t.TempDir()
				t.Run("CloneCanonical", doGitClone(dstPath, createSSHUrl("org3/platform/Backend/repo3.git", u)))
				t.Run("Push", func(t *testing.T) {
					doAddChangesToCheckout(dstPath, "grouped.txt")(t)
					doGitPushTestRepository(dstPath, "origin", "master")(t)
				})
				t.Run("CloneAlias", doGitClone(t.TempDir(), createSSHUrl("org3/repo3.git", u)))
				t.Run("CloneUnknownGroup", doGitCloneFail(createSSHUrl("org3/nosuch/repo3.git", u)))
				t.Run("ClonePrivateGroupOfOtherRepo", doGitCloneFail(createSSHUrl("org3/secret/repo3.git", u))) // a private path only leads to its own repositories

				t.Run("NoPushCreateInGroup", func(t *testing.T) {
					newPath := t.TempDir()
					require.NoError(t, os.WriteFile(newPath+"/README.md", []byte("x"), 0o644))
					doGitInitTestRepository(newPath)(t)
					doGitAddRemote(newPath, "origin", createSSHUrl("org3/platform/pushed.git", u))(t)
					doGitPushTestRepositoryFail(newPath, "origin", "master")(t)
					unittest.AssertNotExistsBean(t, &repo_model.Repository{OwnerID: 3, LowerName: "pushed"})
				})
			})
		})

		t.Run("SSHHiddenFromKeyWithoutAccess", func(t *testing.T) {
			require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5}), 3)) // private repo, org3/secret is private
			keyContent := "sk-ecdsa-sha2-nistp256@openssh.com AAAAInNrLWVjZHNhLXNoYTItbmlzdHAyNTZAb3BlbnNzaC5jb20AAAAIbmlzdHAyNTYAAABBBGXEEzWmm1dxb+57RoK5KVCL0w2eNv9cqJX2AGGVlkFsVDhOXHzsadS3LTK4VlEbbrDMJdoti9yM8vclA8IeRacAAAAEc3NoOg== nocomment"
			deployKey, err := deploykey_model.AddDeployKeySSH(t.Context(), 1, "other-repo", keyContent, perm.AccessModeRead)
			require.NoError(t, err)
			for _, group := range []string{"secret", "nosuch"} {
				_, extra := private.ServCommand(t.Context(), deployKey.KeyID, "org3", group, "repo5", perm.AccessModeRead, "git-upload-pack", "")
				assert.Equal(t, http.StatusNotFound, extra.StatusCode, group)
				assert.Equal(t, "Cannot find repository org3/repo5", extra.UserMsg, group)
			}
		})

		t.Run("GoGet", func(t *testing.T) {
			resp := session.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/repo21/sub/pkg?go-get=1"), http.StatusOK)
			appURL, _ := url.Parse(setting.AppURL)
			assert.Contains(t, resp.Body.String(), fmt.Sprintf(`content="%s/org3/platform/repo21 git %sorg3/platform/repo21.git"`, appURL.Host, setting.AppURL))

			resp = MakeRequest(t, NewRequest(t, "GET", "/org3/platform/Backend/repo3?go-get=1"), http.StatusOK)
			assert.Contains(t, resp.Body.String(), fmt.Sprintf(`content="%s/org3/platform git`, appURL.Host), "callers who cannot read the repo get the flat answer")
			assert.NotContains(t, resp.Body.String(), "repo3")
			assert.NotContains(t, resp.Body.String(), "Backend")
		})

		t.Run("CrossReference", func(t *testing.T) {
			target := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: 3, Index: 1})
			token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteIssue)
			newIssue := func(body string) int64 {
				req := NewRequestWithJSON(t, "POST", "/api/v1/repos/user2/repo1/issues", &api.CreateIssueOption{Title: "ref", Body: body}).AddTokenAuth(token)
				return DecodeJSON(t, MakeRequest(t, req, http.StatusCreated), &api.Issue{}).ID
			}
			ref := newIssue("see " + setting.AppURL + "org3/platform/Backend/repo3/issues/1")
			unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: target.ID, RefRepoID: 1, RefIssueID: ref, RefAction: references.XRefActionNone})
			wrong := newIssue("see " + setting.AppURL + "org3/secret/repo3/issues/1")
			unittest.AssertNotExistsBean(t, &issues_model.Comment{IssueID: target.ID, RefIssueID: wrong})

			resp := session.MakeRequest(t, NewRequest(t, "GET", fmt.Sprintf("/user2/repo1/issues/%d", unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: ref}).Index)), http.StatusOK)
			assert.Contains(t, resp.Body.String(), "org3/repo3#1", "a grouped issue URL renders like its alias")
		})
	})
}

func TestOrgGroupPages(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	namespace.ForgetOwner("org3")
	owner := loginUser(t, "user2")
	member := loginUser(t, "user4") // org3 member without an all-repositories team
	anon := emptyTestSession(t)
	anon.MakeRequest(t, NewRequest(t, "GET", "/org3/secret/-/settings"), http.StatusNotFound) // as for a missing group, before any sign-in prompt
	anon.MakeRequest(t, NewRequest(t, "GET", "/org3/nosuch/-/settings"), http.StatusNotFound)
	owner.MakeRequest(t, NewRequest(t, "GET", "/org3/-/group/0"), http.StatusNotFound)
	owner.MakeRequest(t, NewRequest(t, "GET", "/org3/-/group/abc/settings"), http.StatusNotFound)

	t.Run("Visibility", func(t *testing.T) {
		resp := anon.MakeRequest(t, NewRequest(t, "GET", "/org3"), http.StatusOK)
		assert.Contains(t, resp.Body.String(), `href="/org3/platform"`)
		assert.NotContains(t, resp.Body.String(), `href="/org3/secret"`)
		resp = owner.MakeRequest(t, NewRequest(t, "GET", "/org3"), http.StatusOK)
		assert.Contains(t, resp.Body.String(), `href="/org3/secret"`)

		anon.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/Backend"), http.StatusOK)
		anon.MakeRequest(t, NewRequest(t, "GET", "/org3/secret"), http.StatusNotFound)
		anon.MakeRequest(t, NewRequest(t, "GET", "/org3/-/group/3"), http.StatusNotFound)
		member.MakeRequest(t, NewRequest(t, "GET", "/org3/secret"), http.StatusNotFound)
		owner.MakeRequest(t, NewRequest(t, "GET", "/org3/secret"), http.StatusOK)
		anon.MakeRequest(t, NewRequest(t, "GET", "/user2/-/group/1"), http.StatusNotFound)

		repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
		require.NoError(t, repo_service.MoveRepositoryToGroup(t.Context(), repo3, 3))
		require.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), repo3, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5}), perm.AccessModeRead))
		collaborator := loginUser(t, "user5")
		resp = collaborator.MakeRequest(t, NewRequest(t, "GET", "/org3/secret"), http.StatusOK)
		assert.Contains(t, resp.Body.String(), `href="/org3/secret/repo3"`)
		collaborator.MakeRequest(t, NewRequest(t, "GET", "/org3/secret/-/settings"), http.StatusNotFound)

		resp = owner.MakeRequest(t, NewRequest(t, "GET", "/org3/-/groups/search?for=manage"), http.StatusOK)
		assert.Contains(t, resp.Body.String(), `"full_path":"secret"`)
		resp = anon.MakeRequest(t, NewRequest(t, "GET", "/org3/-/groups/search"), http.StatusOK)
		assert.NotContains(t, resp.Body.String(), "secret")
	})

	t.Run("Manage", func(t *testing.T) {
		resp := owner.MakeRequest(t, NewRequestWithValues(t, "POST", "/org3/-/groups/new?parent=1", map[string]string{"name": "infra", "description": "Infrastructure"}), http.StatusOK)
		assert.Equal(t, "/org3/platform/infra", *test.ParseJSONRedirect(resp.Body.Bytes()).Redirect)
		resp = owner.MakeRequest(t, NewRequestWithValues(t, "POST", "/org3/-/groups/new", map[string]string{"name": "repo21"}), http.StatusBadRequest)
		assert.NotEmpty(t, test.ParseJSONError(resp.Body.Bytes()).ErrorMessage)
		member.MakeRequest(t, NewRequestWithValues(t, "POST", "/org3/-/groups/new", map[string]string{"name": "nope"}), http.StatusNotFound)

		infra := unittest.AssertExistsAndLoadBean(t, &organization.Group{OwnerID: 3, LowerName: "infra"})
		settings := fmt.Sprintf("/org3/-/group/%d/settings", infra.ID)
		owner.MakeRequest(t, NewRequestWithValues(t, "POST", settings, map[string]string{"action": "update", "name": "infrastructure", "description": "x"}), http.StatusOK)
		resp = owner.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/infra"), http.StatusTemporaryRedirect)
		assert.Equal(t, "/org3/platform/infrastructure", test.RedirectURL(resp))
		resp = owner.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/infra/-/settings"), http.StatusTemporaryRedirect)
		assert.Equal(t, "/org3/platform/infrastructure/-/settings", test.RedirectURL(resp))

		owner.MakeRequest(t, NewRequestWithValues(t, "POST", settings, map[string]string{"action": "move", "parent": "0"}), http.StatusOK)
		assert.Zero(t, unittest.AssertExistsAndLoadBean(t, &organization.Group{ID: infra.ID}).ParentID)
		resp = owner.MakeRequest(t, NewRequestWithValues(t, "POST", "/org3/-/group/1/settings", map[string]string{"action": "move", "parent": "2"}), http.StatusBadRequest)
		assert.NotEmpty(t, test.ParseJSONError(resp.Body.Bytes()).ErrorMessage)

		resp = owner.MakeRequest(t, NewRequestWithValues(t, "POST", "/org3/-/group/1/settings", map[string]string{"action": "delete"}), http.StatusBadRequest)
		assert.NotEmpty(t, test.ParseJSONError(resp.Body.Bytes()).ErrorMessage)
		resp = owner.MakeRequest(t, NewRequestWithValues(t, "POST", settings, map[string]string{"action": "delete"}), http.StatusOK)
		assert.Equal(t, "/org3", *test.ParseJSONRedirect(resp.Body.Bytes()).Redirect)
		unittest.AssertNotExistsBean(t, &organization.Group{ID: infra.ID})
	})

	t.Run("OrgWithoutGroupsUnchanged", func(t *testing.T) {
		resp := anon.MakeRequest(t, NewRequest(t, "GET", "/org26"), http.StatusOK)
		assert.NotContains(t, resp.Body.String(), "org-group")
		assert.NotContains(t, resp.Body.String(), "/-/groups/new")
	})
}

func TestOrgGroupReposUI(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	namespace.ForgetOwner("org3")
	owner := loginUser(t, "user2")

	t.Run("Create", func(t *testing.T) {
		resp := owner.MakeRequest(t, NewRequest(t, "GET", "/repo/create?org=3&group=1"), http.StatusOK)
		htmlDoc := NewHTMLParser(t, resp.Body)
		assert.Equal(t, "1", htmlDoc.GetInputValueByName("group_id"))
		assert.Contains(t, htmlDoc.Find("#repo_group_dropdown .text").Text(), "platform")

		resp = owner.MakeRequest(t, NewRequestWithValues(t, "POST", "/repo/create", map[string]string{"uid": "3", "repo_name": "grouped", "group_id": "1"}), http.StatusOK)
		assert.Equal(t, "/org3/platform/grouped", *test.ParseJSONRedirect(resp.Body.Bytes()).Redirect)
		resp = owner.MakeRequest(t, NewRequestWithValues(t, "POST", "/repo/create", map[string]string{"uid": "3", "repo_name": "secret"}), http.StatusBadRequest)
		assert.Equal(t, "The repository name is already used.", test.ParseJSONError(resp.Body.Bytes()).ErrorMessage, "a group collision reads like a repository one")
		resp = owner.MakeRequest(t, NewRequestWithValues(t, "POST", "/repo/create", map[string]string{"uid": "3", "repo_name": "public-secret", "group_id": "3"}), http.StatusBadRequest)
		assert.NotEmpty(t, test.ParseJSONError(resp.Body.Bytes()).ErrorMessage)
		resp = owner.MakeRequest(t, NewRequestWithValues(t, "POST", "/repo/create", map[string]string{"uid": "3", "repo_name": "from-template", "group_id": "1", "repo_template": "44", "git_content": "true"}), http.StatusBadRequest)
		assert.NotEmpty(t, test.ParseJSONError(resp.Body.Bytes()).ErrorMessage)

		resp = loginUser(t, "user4").MakeRequest(t, NewRequest(t, "GET", "/org3/-/groups/search?for=create-repo"), http.StatusOK)
		assert.JSONEq(t, "[]", resp.Body.String(), "a member who cannot create repositories gets no targets")
		resp = owner.MakeRequest(t, NewRequest(t, "GET", "/org3/-/groups/search?for=create-repo"), http.StatusOK)
		assert.Contains(t, resp.Body.String(), `{"id":0,"full_path":""}`)
	})

	t.Run("Move", func(t *testing.T) {
		resp := owner.MakeRequest(t, NewRequestWithValues(t, "POST", "/org3/repo21/settings", map[string]string{"action": "group", "group_id": "2"}), http.StatusOK)
		assert.Equal(t, "/org3/platform/Backend/repo21/settings", *test.ParseJSONRedirect(resp.Body.Bytes()).Redirect)
		assert.EqualValues(t, 2, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 32}).GroupID)
		resp = owner.MakeRequest(t, NewRequestWithValues(t, "POST", "/org3/repo21/settings", map[string]string{"action": "group", "group_id": "3"}), http.StatusBadRequest)
		assert.NotEmpty(t, test.ParseJSONError(resp.Body.Bytes()).ErrorMessage)
		loginUser(t, "user4").MakeRequest(t, NewRequestWithValues(t, "POST", "/org3/repo21/settings", map[string]string{"action": "group", "group_id": "0"}), http.StatusNotFound)
	})

	t.Run("Display", func(t *testing.T) {
		resp := owner.MakeRequest(t, NewRequest(t, "GET", "/org3/platform/Backend/repo21"), http.StatusOK)
		header := NewHTMLParser(t, resp.Body).Find(".repo-header")
		assert.Equal(t, 1, header.Find(`a[href="/org3/platform"]`).Length())
		assert.Equal(t, 1, header.Find(`a[href="/org3/platform/Backend"]`).Length())

		resp = owner.MakeRequest(t, NewRequest(t, "GET", "/org3/-/repositories?group=2"), http.StatusOK)
		title := NewHTMLParser(t, resp.Body).Find(".item-title")
		assert.Equal(t, 1, title.Find("a.name").Length(), "the group filter only lists the group's repositories")
		assert.Equal(t, 1, title.Find(`a[href="/org3/platform"]`).Length())
		assert.Equal(t, 1, title.Find(`a[href="/org3/platform/Backend"]`).Length())

		resp = owner.MakeRequest(t, NewRequest(t, "GET", "/repo/search?uid=3&q=repo21"), http.StatusOK)
		assert.Contains(t, resp.Body.String(), `"full_path":"org3/platform/Backend/repo21"`)
		assert.Contains(t, resp.Body.String(), `"name":"repo21"`)
	})

	t.Run("MigrateNeedsTopLevel", func(t *testing.T) {
		creators := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 12}) // user28 can create repositories
		require.NoError(t, org_service.SetTeamGroupScope(t.Context(), creators, []int64{1}))
		groupCreator := loginUser(t, "user28")
		groupCreator.MakeRequest(t, NewRequest(t, "GET", "/repo/create?org=3"), http.StatusOK)
		groupCreator.MakeRequest(t, NewRequest(t, "GET", "/repo/migrate?org=3&service_type=1"), http.StatusForbidden)
		groupCreator.MakeRequest(t, NewRequestWithValues(t, "POST", "/repo/migrate", map[string]string{
			"clone_addr": "https://example.com/repo.git", "uid": "3", "repo_name": "migrated", "service": "1",
		}), http.StatusForbidden)
	})

	t.Run("GroupLinksForTeamViewer", func(t *testing.T) {
		repo3 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3}) // private
		require.NoError(t, repo_model.SetRepositoryGroup(t.Context(), repo3, 3, "secret"))
		team := &organization.Team{OrgID: 3, Name: "secret-readers", AccessMode: perm.AccessModeRead, Units: []*organization.TeamUnit{{OrgID: 3, Type: unit.TypeCode, AccessMode: perm.AccessModeRead}}}
		require.NoError(t, org_service.NewTeam(t.Context(), team))
		require.NoError(t, org_service.AddTeamMember(t.Context(), team, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})))
		require.NoError(t, repo_service.TeamAddRepository(t.Context(), team, repo3))

		viewer := loginUser(t, "user5")
		resp := viewer.MakeRequest(t, NewRequest(t, "GET", "/explore/repos?q=repo3"), http.StatusOK)
		link, ok := NewHTMLParser(t, resp.Body).Find(`.item-title a[href="/org3/secret"]`).Attr("href")
		require.True(t, ok, "a viewer with access to the repository gets a link to its private group")
		viewer.MakeRequest(t, NewRequest(t, "GET", link), http.StatusOK)

		scoped := &organization.Team{OrgID: 3, Name: "secret-scope", AccessMode: perm.AccessModeRead, Units: []*organization.TeamUnit{{OrgID: 3, Type: unit.TypeCode, AccessMode: perm.AccessModeRead}}}
		require.NoError(t, org_service.NewTeam(t.Context(), scoped))
		require.NoError(t, org_service.SetTeamGroupScope(t.Context(), scoped, []int64{3}))
		require.NoError(t, org_service.AddTeamMember(t.Context(), scoped, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 8})))
		scopedViewer := loginUser(t, "user8")
		resp = scopedViewer.MakeRequest(t, NewRequest(t, "GET", "/explore/repos?q=repo3"), http.StatusOK)
		assert.Equal(t, 1, NewHTMLParser(t, resp.Body).Find(`.item-title a[href="/org3/secret"]`).Length(), "a group-scoped team member gets the link too")
		scopedViewer.MakeRequest(t, NewRequest(t, "GET", "/org3/secret"), http.StatusOK)

		resp = MakeRequest(t, NewRequest(t, "GET", "/explore/repos?q=repo3"), http.StatusOK)
		assert.NotContains(t, resp.Body.String(), "/org3/secret")
		MakeRequest(t, NewRequest(t, "GET", "/org3/secret"), http.StatusNotFound)
	})
}

func TestOrgGroupTeamScopeUI(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	owner := loginUser(t, "user2")

	resp := owner.MakeRequest(t, NewRequest(t, "GET", "/org/org3/teams/team1/edit"), http.StatusOK)
	htmlDoc := NewHTMLParser(t, resp.Body)
	assert.Equal(t, 1, htmlDoc.Find(`input[name="repo_access"][value="groups"]`).Length())
	assert.Equal(t, 1, htmlDoc.Find(`.team-group-scope .item[data-value="2"]`).Length())

	edit := func(values map[string]string, status int) *httptest.ResponseRecorder {
		base := map[string]string{"team_name": "team1", "permission": "write", "visibility": "private"}
		maps.Copy(base, values)
		return owner.MakeRequest(t, NewRequestWithValues(t, "POST", "/org/org3/teams/team1/edit", base), status)
	}
	edit(map[string]string{"repo_access": "groups", "group_ids": "1,2"}, http.StatusOK)
	team := unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2})
	assert.True(t, team.IsGroupScoped)
	unittest.AssertCount(t, &organization.TeamGroup{TeamID: 2}, 2)
	unittest.AssertNotExistsBean(t, &organization.TeamRepo{TeamID: 2, RepoID: 3}) // repo3 is outside the groups

	owner.MakeRequest(t, NewRequestWithValues(t, "POST", "/org/org3/teams/team1/action/repo/add", map[string]string{"repo_name": "repo3"}), http.StatusSeeOther)
	unittest.AssertNotExistsBean(t, &organization.TeamRepo{TeamID: 2, RepoID: 3})
	assert.Contains(t, owner.GetCookieFlashMessage().ErrorMsg, "follow its groups")

	resp = edit(map[string]string{"repo_access": "groups", "group_ids": "99", "permission": "admin"}, http.StatusBadRequest)
	assert.NotEmpty(t, test.ParseJSONError(resp.Body.Bytes()).ErrorMessage)
	assert.Equal(t, team.AccessMode, unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2}).AccessMode, "a failed edit changes nothing")
	owner.MakeRequest(t, NewRequestWithValues(t, "POST", "/org/org3/teams/new", map[string]string{
		"team_name": "invalid-scope", "permission": "read", "visibility": "private", "repo_access": "groups", "group_ids": "99", "unit_1": "1",
	}), http.StatusBadRequest)
	unittest.AssertNotExistsBean(t, &organization.Team{OrgID: 3, LowerName: "invalid-scope"})

	edit(map[string]string{"repo_access": "specific", "team_name": "Owners"}, http.StatusBadRequest)
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2}).IsGroupScoped, "a failed rename keeps the group scope")
	edit(map[string]string{"repo_access": "specific"}, http.StatusOK)
	assert.False(t, unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2}).IsGroupScoped)
	unittest.AssertCount(t, &organization.TeamGroup{TeamID: 2}, 0)

	edit(map[string]string{"repo_access": "groups", "group_ids": "3"}, http.StatusOK)
	edit(map[string]string{"repo_access": "all"}, http.StatusOK)
	team = unittest.AssertExistsAndLoadBean(t, &organization.Team{ID: 2})
	assert.True(t, team.IncludesAllRepositories)
	assert.False(t, team.IsGroupScoped)
	unittest.AssertCount(t, &organization.TeamGroup{TeamID: 2}, 0)

	owner.MakeRequest(t, NewRequestWithValues(t, "POST", "/org/org3/teams/new", map[string]string{
		"team_name": "scoped", "permission": "read", "visibility": "private", "repo_access": "groups", "group_ids": "1", "unit_1": "1",
	}), http.StatusOK)
	scoped := unittest.AssertExistsAndLoadBean(t, &organization.Team{OrgID: 3, LowerName: "scoped"})
	assert.True(t, scoped.IsGroupScoped)
	unittest.AssertExistsAndLoadBean(t, &organization.TeamGroup{TeamID: scoped.ID, GroupID: 1})
}
