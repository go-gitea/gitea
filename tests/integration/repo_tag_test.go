// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git/gitcmd"
	api "gitea.dev/modules/structs"
	"gitea.dev/services/release"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateNewTagProtected(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})

	t.Run("Code", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()

		err := release.CreateNewTag(t.Context(), owner, repo, "master", "t-first", "first tag")
		assert.NoError(t, err)

		err = release.CreateNewTag(t.Context(), owner, repo, "master", "v-2", "second tag")
		assert.Error(t, err)
		assert.True(t, release.IsErrProtectedTagName(err))

		err = release.CreateNewTag(t.Context(), owner, repo, "master", "v-1.1", "third tag")
		assert.NoError(t, err)
	})

	t.Run("Git", func(t *testing.T) {
		onGiteaRun(t, func(t *testing.T, u *url.URL) {
			httpContext := NewAPITestContext(t, owner.Name, repo.Name)

			dstPath := t.TempDir()

			u.Path = httpContext.GitPath()
			u.User = url.UserPassword(owner.Name, userPassword)

			doGitClone(dstPath, u)(t)

			_, _, err := gitcmd.NewCommand("tag", "v-2").WithDir(dstPath).RunStdString(t.Context())
			assert.NoError(t, err)

			_, _, err = gitcmd.NewCommand("push", "--tags").WithDir(dstPath).RunStdString(t.Context())
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "Tag v-2 is protected")
		})
	})

	t.Run("GitTagForce", func(t *testing.T) {
		onGiteaRun(t, func(t *testing.T, u *url.URL) {
			httpContext := NewAPITestContext(t, owner.Name, repo.Name)

			dstPath := t.TempDir()

			u.Path = httpContext.GitPath()
			u.User = url.UserPassword(owner.Name, userPassword)

			doGitClone(dstPath, u)(t)

			_, _, err := gitcmd.NewCommand("tag", "v-1.1", "-m", "force update", "--force").
				WithDir(dstPath).
				RunStdString(t.Context())
			require.NoError(t, err)

			_, _, err = gitcmd.NewCommand("push", "--tags").WithDir(dstPath).RunStdString(t.Context())
			require.NoError(t, err)

			_, _, err = gitcmd.NewCommand("tag", "v-1.1", "-m", "force update v2", "--force").WithDir(dstPath).RunStdString(t.Context())
			require.NoError(t, err)

			_, _, err = gitcmd.NewCommand("push", "--tags").WithDir(dstPath).RunStdString(t.Context())
			require.Error(t, err)
			assert.Contains(t, err.Error(), "the tag already exists in the remote")

			_, _, err = gitcmd.NewCommand("push", "--tags", "--force").WithDir(dstPath).RunStdString(t.Context())
			require.NoError(t, err)
			req := NewRequestf(t, "GET", "/%s/releases/tag/v-1.1", repo.FullName())
			resp := MakeRequest(t, req, http.StatusOK)
			htmlDoc := NewHTMLParser(t, resp.Body)
			tagsTab := htmlDoc.Find(".release-list-title")
			assert.Contains(t, tagsTab.Text(), "force update v2")
		})
	})

	// Cleanup
	releases, err := db.Find[repo_model.Release](t.Context(), repo_model.FindReleasesOptions{
		IncludeTags: true,
		TagNames:    []string{"v-1", "v-1.1"},
		RepoID:      repo.ID,
	})
	assert.NoError(t, err)

	for _, release := range releases {
		_, err = db.DeleteByID[repo_model.Release](t.Context(), release.ID)
		assert.NoError(t, err)
	}

	protectedTags, err := git_model.GetProtectedTags(t.Context(), repo.ID)
	assert.NoError(t, err)

	for _, protectedTag := range protectedTags {
		err = git_model.DeleteProtectedTag(t.Context(), protectedTag)
		assert.NoError(t, err)
	}
}

func TestRepushTag(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
		session := loginUser(t, owner.LowerName)
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

		httpContext := NewAPITestContext(t, owner.Name, repo.Name)

		dstPath := t.TempDir()

		u.Path = httpContext.GitPath()
		u.User = url.UserPassword(owner.Name, userPassword)

		doGitClone(dstPath, u)(t)

		// create and push a tag
		_, _, err := gitcmd.NewCommand("tag", "v2.0").WithDir(dstPath).RunStdString(t.Context())
		assert.NoError(t, err)
		_, _, err = gitcmd.NewCommand("push", "origin", "--tags", "v2.0").WithDir(dstPath).RunStdString(t.Context())
		assert.NoError(t, err)
		// create a release for the tag
		createdRelease := createNewReleaseUsingAPI(t, token, owner, repo, "v2.0", "", "Release of v2.0", "desc")
		assert.False(t, createdRelease.IsDraft)
		// delete the tag
		_, _, err = gitcmd.NewCommand("push", "origin", "--delete", "v2.0").WithDir(dstPath).RunStdString(t.Context())
		assert.NoError(t, err)

		// query the release by API with no auth and it should be 404
		req := NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/%s/releases/tags/%s", owner.Name, repo.Name, "v2.0"))
		MakeRequest(t, req, http.StatusNotFound)

		// query the release by API and it should be a draft
		req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/%s/releases/tags/%s", owner.Name, repo.Name, "v2.0")).AddTokenAuth(token)
		resp := MakeRequest(t, req, http.StatusOK)
		respRelease := DecodeJSON(t, resp, &api.Release{})
		assert.True(t, respRelease.IsDraft)

		// re-push the tag
		_, _, err = gitcmd.NewCommand("push", "origin", "--tags", "v2.0").WithDir(dstPath).RunStdString(t.Context())
		assert.NoError(t, err)
		// query the release by API and it should not be a draft
		req = NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/%s/releases/tags/%s", owner.Name, repo.Name, "v2.0"))
		resp = MakeRequest(t, req, http.StatusOK)
		respRelease = DecodeJSON(t, resp, &api.Release{})
		assert.False(t, respRelease.IsDraft)

		t.Run("Immutable", func(t *testing.T) {
			doAPIEditRepository(httpContext, &api.EditRepoOption{ImmutableReleases: new(true)})(t)
			rel := createNewReleaseUsingAPI(t, token, owner, repo, "imm-1", "master", "imm-1", "")
			assert.True(t, rel.IsImmutable)

			htmlDoc := NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", repo.Link()+"/releases/edit/imm-1"), http.StatusOK).Body)
			assert.Contains(t, htmlDoc.Find(".ui.info.message").Text(), "You cannot change the tag, target or assets")
			AssertHTMLElement(t, htmlDoc, ".dropzone", 0)
			MakeRequest(t, NewRequest(t, "POST", rel.UploadURL+"?name=a.txt").AddTokenAuth(token), http.StatusUnprocessableEntity)

			push := func(refspecs ...string) error {
				return gitcmd.NewCommand("push", "origin").AddDynamicArguments(refspecs...).WithDir(dstPath).RunWithStderr(t.Context())
			}
			assert.ErrorContains(t, push("+origin/DefaultBranch:refs/tags/imm-1"), "Tag imm-1 is immutable")
			assert.ErrorContains(t, push(":refs/tags/imm-1"), "Tag imm-1 is immutable")

			MakeRequest(t, NewRequest(t, "DELETE", rel.URL).AddTokenAuth(token), http.StatusNoContent)
			assert.NoError(t, push(":refs/tags/imm-1", "HEAD:refs/tags/draft-release"))
			assert.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Release{ID: 4}).IsDraft)
			assert.ErrorContains(t, push("origin/DefaultBranch:refs/heads/imm-1"), "Ref refs/heads/imm-1 is reserved")
			assert.ErrorContains(t, push("origin/DefaultBranch:refs/imm-1"), "Ref refs/imm-1 is reserved")
			assert.ErrorContains(t, push("origin/DefaultBranch:refs/remotes/imm-1/HEAD"), "Ref refs/remotes/imm-1/HEAD is reserved")
			testAPIRenameBranch(t, owner.Name, owner.Name, repo.Name, "DefaultBranch", "imm-1", http.StatusUnprocessableEntity)

			doAPIEditRepository(httpContext, &api.EditRepoOption{HasReleases: new(false)})(t)
			doAPIEditRepository(httpContext, &api.EditRepoOption{ImmutableReleases: new(true)}, func(t *testing.T, apiRepo api.Repository) {
				assert.False(t, apiRepo.HasReleases)
			})(t)
			MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/org3/repo5", &api.EditRepoOption{ImmutableReleases: new(true)}).AddTokenAuth(token), http.StatusOK)
			assert.False(t, unittest.AssertExistsAndLoadBean(t, &repo_model.RepoUnit{RepoID: 5, Type: unit.TypeReleases}).ReleasesConfig().ImmutableReleases)
		})
	})
}

func TestProtectedTagSystemUsers(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	token := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteRepository)
	path := "/api/v1/repos/user2/repo1/tag_protections"

	t.Run("API", func(t *testing.T) {
		resp := MakeRequest(t, NewRequestWithJSON(t, "POST", path, &api.CreateTagProtectionOption{
			NamePattern: "sys-*", WhitelistUsernames: []string{"user2", "gitea-actions", "gitea:deploy-key"},
		}).AddTokenAuth(token), http.StatusCreated)
		pt := DecodeJSON(t, resp, &api.TagProtection{})
		assert.Equal(t, []string{"user2", "gitea-actions", "gitea:deploy-key"}, pt.WhitelistUsernames)

		resp = MakeRequest(t, NewRequestWithJSON(t, "PATCH", fmt.Sprintf("%s/%d", path, pt.ID), &api.EditTagProtectionOption{
			WhitelistUsernames: []string{"gitea-actions"},
		}).AddTokenAuth(token), http.StatusOK)
		pt = DecodeJSON(t, resp, &api.TagProtection{})
		assert.Equal(t, []string{"gitea-actions"}, pt.WhitelistUsernames)

		MakeRequest(t, NewRequestWithJSON(t, "POST", path, &api.CreateTagProtectionOption{
			NamePattern: "missing-*", WhitelistUsernames: []string{"no-such-user"},
		}).AddTokenAuth(token), http.StatusUnprocessableEntity)
	})

	t.Run("Web", func(t *testing.T) {
		session := loginUser(t, "user2")
		resp := session.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/settings/tags"), http.StatusOK)
		htmlDoc := NewHTMLParser(t, resp.Body)
		menu := htmlDoc.Find(`input[name="allowlist_users"] ~ .menu`)
		assert.Equal(t, 1, menu.Find(fmt.Sprintf(`.item[data-value="%d"]`, user_model.ActionsUserID)).Length())
		assert.Equal(t, 1, menu.Find(fmt.Sprintf(`.item[data-value="%d"]`, user_model.DeployKeyUserID)).Length())
		assert.Contains(t, htmlDoc.Find("table").Text(), "gitea-actions")
		assert.Zero(t, htmlDoc.Find(`table a[href$="/gitea-actions"]`).Length())
	})
}

func TestProtectedTagCreateDeletePermissions(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		token := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteRepository)
		path := "/api/v1/repos/user2/repo1/tag_protections"
		boolPtr := func(b bool) *bool { return &b }

		t.Run("API", func(t *testing.T) {
			// nothing is allowed to anyone
			MakeRequest(t, NewRequestWithJSON(t, "POST", path, &api.CreateTagProtectionOption{NamePattern: "empty-*"}).
				AddTokenAuth(token), http.StatusBadRequest)

			// clients which only know the combined allowlist keep the same permission for creating and deleting
			resp := MakeRequest(t, NewRequestWithJSON(t, "POST", path, &api.CreateTagProtectionOption{
				NamePattern: "legacy-*", WhitelistUsernames: []string{"user2"},
			}).AddTokenAuth(token), http.StatusCreated)
			pt := DecodeJSON(t, resp, &api.TagProtection{})
			assert.Equal(t, []string{"user2"}, pt.WhitelistUsernames)
			assert.Equal(t, []string{"user2"}, pt.DeleteWhitelistUsernames)

			resp = MakeRequest(t, NewRequestWithJSON(t, "POST", path, &api.CreateTagProtectionOption{
				NamePattern: "split-*", WhitelistUsernames: []string{"user2"},
				AllowDeleteWriteAccess: boolPtr(false),
			}).AddTokenAuth(token), http.StatusCreated)
			pt = DecodeJSON(t, resp, &api.TagProtection{})
			assert.Equal(t, []string{"user2"}, pt.WhitelistUsernames)
			assert.Empty(t, pt.DeleteWhitelistUsernames)
			assert.False(t, pt.AllowDeleteWriteAccess)

			resp = MakeRequest(t, NewRequestWithJSON(t, "PATCH", fmt.Sprintf("%s/%d", path, pt.ID), &api.EditTagProtectionOption{
				AllowCreateWriteAccess: boolPtr(true), DeleteWhitelistUsernames: []string{"user2"},
			}).AddTokenAuth(token), http.StatusOK)
			pt = DecodeJSON(t, resp, &api.TagProtection{})
			assert.True(t, pt.AllowCreateWriteAccess)
			assert.Equal(t, []string{"user2"}, pt.WhitelistUsernames)
			assert.Equal(t, []string{"user2"}, pt.DeleteWhitelistUsernames)
		})

		t.Run("Web", func(t *testing.T) {
			session := loginUser(t, "user2")
			req := NewRequestWithValues(t, "POST", "/user2/repo1/settings/tags", map[string]string{
				"name_pattern":           "web-*",
				"allow_create_writers":   "true",
				"delete_allowlist_users": "2",
			})
			session.MakeRequest(t, req, http.StatusSeeOther)

			protectedTag, err := git_model.GetProtectedTagByNamePattern(t.Context(), 1, "web-*")
			require.NoError(t, err)
			require.NotNil(t, protectedTag)
			assert.True(t, protectedTag.AllowCreateWriters)
			assert.Empty(t, protectedTag.AllowlistUserIDs)
			assert.False(t, protectedTag.EffectiveDelete().AllowWriters)
			assert.Equal(t, []int64{2}, protectedTag.EffectiveDelete().AllowlistUserIDs)

			resp := session.MakeRequest(t, NewRequest(t, "GET", fmt.Sprintf("/user2/repo1/settings/tags/%d", protectedTag.ID)), http.StatusOK)
			htmlDoc := NewHTMLParser(t, resp.Body)
			_, checked := htmlDoc.Find(`input[name="allow_create_writers"]`).Attr("checked")
			assert.True(t, checked)
			_, checked = htmlDoc.Find(`input[name="allow_delete_writers"]`).Attr("checked")
			assert.False(t, checked)
			assert.Equal(t, "2", htmlDoc.Find(`input[name="delete_allowlist_users"]`).AttrOr("value", ""))

			resp = session.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/settings/tags"), http.StatusOK)
			assert.Contains(t, NewHTMLParser(t, resp.Body).Find("table").Text(), "Write access")
		})

		t.Run("Git", func(t *testing.T) {
			// everyone with write access may create, but nobody may delete
			resp := MakeRequest(t, NewRequestWithJSON(t, "POST", path, &api.CreateTagProtectionOption{
				NamePattern: "git-*", AllowCreateWriteAccess: boolPtr(true), WhitelistUsernames: []string{}, DeleteWhitelistUsernames: []string{},
			}).AddTokenAuth(token), http.StatusCreated)
			pt := DecodeJSON(t, resp, &api.TagProtection{})

			dstPath := t.TempDir()
			u.Path = "/user2/repo1.git"
			u.User = url.UserPassword("user2", userPassword)
			doGitClone(dstPath, u)(t)

			_, _, err := gitcmd.NewCommand("tag", "git-1").WithDir(dstPath).RunStdString(t.Context())
			require.NoError(t, err)
			_, _, err = gitcmd.NewCommand("push", "origin", "git-1").WithDir(dstPath).RunStdString(t.Context())
			require.NoError(t, err)

			_, _, err = gitcmd.NewCommand("push", "origin", "--delete", "git-1").WithDir(dstPath).RunStdString(t.Context())
			require.Error(t, err)
			assert.Contains(t, err.Error(), "Tag git-1 is protected")

			MakeRequest(t, NewRequestWithJSON(t, "PATCH", fmt.Sprintf("%s/%d", path, pt.ID), &api.EditTagProtectionOption{
				AllowDeleteWriteAccess: boolPtr(true),
			}).AddTokenAuth(token), http.StatusOK)
			_, _, err = gitcmd.NewCommand("push", "origin", "--delete", "git-1").WithDir(dstPath).RunStdString(t.Context())
			require.NoError(t, err)
		})
	})
}
