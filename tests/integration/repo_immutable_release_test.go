// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	auth_model "gitea.dev/models/auth"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git/gitcmd"
	api "gitea.dev/modules/structs"

	"github.com/stretchr/testify/assert"
)

func TestImmutableRelease(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
		session := loginUser(t, owner.Name)
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
		base := fmt.Sprintf("/api/v1/repos/%s/%s", owner.Name, repo.Name)
		patchRepo := func(link string, opts *api.EditRepoOption) *httptest.ResponseRecorder {
			return MakeRequest(t, NewRequestWithJSON(t, "PATCH", link, opts).AddTokenAuth(token), http.StatusOK)
		}

		patchRepo(base, &api.EditRepoOption{ImmutableReleases: new(true)})
		rel := createNewReleaseUsingAPI(t, token, owner, repo, "imm-1", "master", "imm-1", "")
		assert.True(t, rel.IsImmutable)

		req := NewRequest(t, "GET", fmt.Sprintf("/%s/%s/releases/edit/imm-1", owner.Name, repo.Name))
		htmlDoc := NewHTMLParser(t, session.MakeRequest(t, req, http.StatusOK).Body)
		assert.Contains(t, htmlDoc.Find(".ui.info.message").Text(), "You cannot change the tag, target or assets")
		AssertHTMLElement(t, htmlDoc, ".dropzone", 0)

		relURL := fmt.Sprintf("%s/releases/%d", base, rel.ID)
		MakeRequest(t, NewRequest(t, "POST", relURL+"/assets?name=a.txt").AddTokenAuth(token), http.StatusUnprocessableEntity)

		dstPath := t.TempDir()
		u.Path = repo.FullName() + ".git"
		u.User = url.UserPassword(owner.Name, userPassword)
		doGitClone(dstPath, u)(t)

		push := func(refspecs ...string) error {
			return gitcmd.NewCommand("push", "origin").AddDynamicArguments(refspecs...).WithDir(dstPath).RunWithStderr(t.Context())
		}
		assert.ErrorContains(t, push("+origin/DefaultBranch:refs/tags/imm-1"), "Tag imm-1 is immutable")
		assert.ErrorContains(t, push(":refs/tags/imm-1"), "Tag imm-1 is immutable")

		MakeRequest(t, NewRequest(t, "DELETE", relURL).AddTokenAuth(token), http.StatusNoContent)
		assert.NoError(t, push(":refs/tags/imm-1", "HEAD:refs/tags/draft-release"))
		assert.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Release{ID: 4}).IsDraft)
		assert.ErrorContains(t, push("origin/DefaultBranch:refs/heads/imm-1"), "Branch name imm-1 is reserved")
		assert.ErrorContains(t, push("origin/DefaultBranch:refs/imm-1"), "Ref refs/imm-1 is reserved")
		MakeRequest(t, NewRequestWithJSON(t, "PATCH", base+"/branches/DefaultBranch", &api.RenameBranchRepoOption{Name: "imm-1"}).AddTokenAuth(token), http.StatusUnprocessableEntity)

		patchRepo(base, &api.EditRepoOption{HasReleases: new(false)})
		assert.False(t, DecodeJSON(t, patchRepo(base, &api.EditRepoOption{ImmutableReleases: new(true)}), &api.Repository{}).HasReleases)
		patchRepo("/api/v1/repos/org3/repo5", &api.EditRepoOption{ImmutableReleases: new(true)})
		assert.False(t, unittest.AssertExistsAndLoadBean(t, &repo_model.RepoUnit{RepoID: 5, Type: unit.TypeReleases}).ReleasesConfig().ImmutableReleases)
	})
}
