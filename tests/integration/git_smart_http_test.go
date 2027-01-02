// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGitSmartHTTP(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		testGitSmartHTTP(t, u)
		testGitSmartHTTPTokenScopes(t)
		testRenamedRepo(t, u)
		testGitArchiveRemote(t, u)
		t.Run("InvalidRPCRequest", testGitSmartHTTPInvalidRPCRequest)
		t.Run("AnonymousAccess-Repo", func(t *testing.T) { testGitSmartHTTPPrivateRepoAnonymousAccess(t, false) })
		t.Run("AnonymousAccess-Wiki", func(t *testing.T) { testGitSmartHTTPPrivateRepoAnonymousAccess(t, true) })
		t.Run("UnitDisabled", func(t *testing.T) {
			for _, repoName := range []string{"big_test_public_1", "big_test_public_1.wiki"} {
				link := "/user15/" + repoName + "/info/refs?service=git-upload-pack"
				MakeRequest(t, NewRequest(t, "GET", link), http.StatusUnauthorized)
				MakeRequest(t, NewRequest(t, "GET", link).AddBasicAuth("user15"), http.StatusNotFound)
			}
		})
		t.Run("GzipBeforeAccessCheck", func(t *testing.T) {
			req := NewRequestWithBody(t, "POST", "/user2/repo1/git-receive-pack", strings.NewReader("")).SetHeader("Content-Encoding", "gzip")
			MakeRequest(t, req, http.StatusBadRequest)
		})
		t.Run("BeingCreated", func(t *testing.T) {
			require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(t.Context(), &repo_model.Repository{ID: 1, Status: repo_model.RepositoryBeingMigrated}, "status"))
			MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/info/refs?service=git-receive-pack").AddBasicAuth("user2"), http.StatusForbidden)
		})
	})
}

func testGitSmartHTTP(t *testing.T, u *url.URL) {
	cases := []struct {
		method, path string
		code         int
		contains     string
	}{
		{
			path: "user2/repo1/info/refs?service=git-upload-pack",
			code: http.StatusOK,
		},
		{
			method: "HEAD",
			path:   "user2/repo1/info/refs?service=git-upload-pack",
			code:   http.StatusOK,
		},
		{
			path:     "user2/repo1.git/info/refs",
			code:     http.StatusBadRequest,
			contains: "Use smart HTTP instead.",
		},
		{
			path:     "user2/repo2.wiki/info/refs?service=git-upload-pack",
			code:     http.StatusOK,
			contains: "ERR wiki doesn't exist",
		},
	}

	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			req, err := http.NewRequest(util.IfZero(tc.method, "GET"), u.String()+tc.path, nil)
			require.NoError(t, err)
			req.SetBasicAuth("user2", userPassword)
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			assert.Equal(t, tc.code, resp.StatusCode)
			respBody, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			if tc.contains != "" {
				assert.Contains(t, string(respBody), tc.contains)
			}
		})
	}
}

func testGitSmartHTTPTokenScopes(t *testing.T) {
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2, OwnerName: "user2", Name: "repo2"})
	require.True(t, repo.IsPrivate)

	session := loginUser(t, "user2")
	badToken := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadNotification)
	readToken := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadRepository)
	writeToken := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
	publicOnlyToken := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopePublicOnly, auth_model.AccessTokenScopeReadRepository)

	t.Run("upload-pack requires read repository scope", func(t *testing.T) {
		path := "/user2/repo2/info/refs?service=git-upload-pack"

		MakeRequest(t, NewRequest(t, "GET", path).AddBasicAuth(badToken, "x-oauth-basic"), http.StatusForbidden)
		MakeRequest(t, NewRequest(t, "GET", path).AddTokenAuth(badToken), http.StatusForbidden)

		resp := MakeRequest(t, NewRequest(t, "GET", path).AddTokenAuth(readToken), http.StatusOK)
		assert.Contains(t, resp.Body.String(), "refs/heads/master")
	})

	t.Run("receive-pack requires write repository scope", func(t *testing.T) {
		path := "/user2/repo2/info/refs?service=git-receive-pack"

		MakeRequest(t, NewRequest(t, "GET", path).AddBasicAuth(readToken, "x-oauth-basic"), http.StatusForbidden)
		MakeRequest(t, NewRequest(t, "GET", path).AddTokenAuth(readToken), http.StatusForbidden)

		resp := MakeRequest(t, NewRequest(t, "GET", path).AddTokenAuth(writeToken), http.StatusOK)
		assert.Contains(t, resp.Body.String(), "refs/heads/master")
	})

	t.Run("public-only scope rejects private repo", func(t *testing.T) {
		path := "/user2/repo2/info/refs?service=git-upload-pack"
		MakeRequest(t, NewRequest(t, "GET", path).AddTokenAuth(publicOnlyToken), http.StatusNotFound)
	})
}

func testRenamedRepo(t *testing.T, u *url.URL) {
	resp := MakeRequest(t, NewRequest(t, "GET", "/user2/oldrepo1/info/refs?service=git-upload-pack"), http.StatusOK)
	assert.Contains(t, resp.Body.String(), "65f1bf27bc3bf70f64657658635e66094edbcb4d refs/tags/v1.1")

	require.NoError(t, repo_model.NewRedirect(t.Context(), 2, unittest.NonexistentID, "broken", "missing"))
	MakeRequest(t, NewRequest(t, "GET", "/user2/broken/info/refs?service=git-receive-pack").AddBasicAuth("user2"), http.StatusInternalServerError)

	require.NoError(t, repo_model.NewRedirect(t.Context(), 2, 2, "oldrepo2", "repo2"))
	for _, name := range []string{"oldrepo2", "unused"} {
		MakeRequest(t, NewRequest(t, "GET", "/user2/"+name+"/info/refs?service=git-upload-pack"), http.StatusUnauthorized)
		resp = MakeRequest(t, NewRequest(t, "GET", "/user2/"+name+"/info/refs?service=git-upload-pack").AddBasicAuth("user4"), http.StatusNotFound)
		assert.Equal(t, "Repository not found", resp.Body.String())
		MakeRequest(t, NewRequest(t, "GET", "/user2/"+name), http.StatusNotFound)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user2/"+name).AddBasicAuth("user4"), http.StatusNotFound)
	}

	cloneURL := u.JoinPath("user2/oldrepo2.git")
	cloneURL.User = url.UserPassword("user2", userPassword)
	require.NoError(t, git.Clone(t.Context(), cloneURL.String(), t.TempDir(), git.CloneRepoOptions{}))

	defer test.MockVariableValue(&setting.Service.RequireSignInViewStrict, true)()
	MakeRequest(t, NewRequest(t, "GET", "/user2/oldrepo1/info/refs?service=git-upload-pack"), http.StatusUnauthorized)
	MakeRequest(t, NewRequest(t, "GET", "/user2/oldrepo1/info/refs?service=git-upload-pack").AddBasicAuth("user2"), http.StatusOK)
}

// testGitSmartHTTPInvalidRPCRequest checks that a git command failure on invalid input is
// reported with an error status instead of "200 OK" with an empty body.
func testGitSmartHTTPInvalidRPCRequest(t *testing.T) {
	// wrong content type is rejected before running git
	req := NewRequestWithBody(t, "POST", "/user2/repo1.git/git-upload-pack", strings.NewReader("0000")).AddBasicAuth("user2")
	MakeRequest(t, req, http.StatusBadRequest)

	// an invalid pkt-line body makes "git upload-pack" fail without writing any output
	req = NewRequestWithBody(t, "POST", "/user2/repo1.git/git-upload-pack", strings.NewReader("invalid pkt-line data")).AddBasicAuth("user2")
	req.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	resp := MakeRequest(t, req, http.StatusInternalServerError)
	assert.NotEmpty(t, resp.Body.String())

	// a valid (empty) request still succeeds
	req = NewRequestWithBody(t, "POST", "/user2/repo1.git/git-upload-pack", strings.NewReader("0000")).AddBasicAuth("user2")
	req.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	MakeRequest(t, req, http.StatusOK)
}

func testGitArchiveRemote(t *testing.T, u *url.URL) {
	u = u.JoinPath("user27/repo49.git")
	t.Run("Fetch HEAD archive", doGitRemoteArchive(u.String(), assertTarArchive, "HEAD"))
	t.Run("Fetch HEAD archive subpath", doGitRemoteArchive(u.String(), assertTarArchive, "HEAD", "test"))
	t.Run("list compression options", doGitRemoteArchive(u.String(), func(t *testing.T, formats string) {
		assert.Contains(t, strings.Fields(formats), "tar")
	}, "--list"))
}

// testGitSmartHTTPPrivateRepoAnonymousAccess tests that a private repo with
// anonymous code access enabled can be cloned without credentials.
func testGitSmartHTTPPrivateRepoAnonymousAccess(t *testing.T, isWiki bool) {
	// repo1 (ID=1) belongs to user2 and is public by default in fixtures
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1, OwnerName: "user2", Name: "repo1"})
	unitType := util.Iif(isWiki, unit.TypeWiki, unit.TypeCode)
	repoLink := "/" + repo.FullName() + util.Iif(isWiki, ".wiki", "")
	gitPullPath := repoLink + "/info/refs?service=git-upload-pack"
	gitPushPath := repoLink + "/info/refs?service=git-receive-pack"

	// make the repo private
	require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(t.Context(), &repo_model.Repository{ID: repo.ID, IsPrivate: true}, "is_private"))

	// without anonymous access: anonymous pull must require auth
	MakeRequest(t, NewRequest(t, "GET", gitPullPath), http.StatusUnauthorized)

	// enable anonymous read access on the unit
	require.NoError(t, repo_model.UpdateRepoUnitPublicAccess(t.Context(), &repo_model.RepoUnit{RepoID: repo.ID, Type: unitType, AnonymousAccessMode: perm.AccessModeRead}))

	// with anonymous code access: anonymous pull must succeed without credentials
	MakeRequest(t, NewRequest(t, "GET", gitPullPath), http.StatusOK)

	// push (receive-pack) must still require auth even with anonymous code access
	MakeRequest(t, NewRequest(t, "GET", gitPushPath), http.StatusUnauthorized)

	// RequireSignInViewStrict must override anonymous access
	defer test.MockVariableValue(&setting.Service.RequireSignInViewStrict, true)()
	MakeRequest(t, NewRequest(t, "GET", gitPullPath), http.StatusUnauthorized)
}
