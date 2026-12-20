// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"gitea.dev/modules/test"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
)

func TestRedirectToCanonicalNameCase(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	assertRedirect := func(t *testing.T, session *TestSession, link, expected string) {
		t.Helper()
		var resp *httptest.ResponseRecorder
		if session == nil {
			resp = MakeRequest(t, NewRequest(t, "GET", link), http.StatusTemporaryRedirect)
		} else {
			resp = session.MakeRequest(t, NewRequest(t, "GET", link), http.StatusTemporaryRedirect)
		}
		assert.Equal(t, expected, test.RedirectURL(resp))
	}

	t.Run("Repo", func(t *testing.T) {
		assertRedirect(t, nil, "/User2/Repo1", "/user2/repo1")
		assertRedirect(t, nil, "/user2/REPO1/issues?state=closed&q=a%2Fb", "/user2/repo1/issues?state=closed&q=a%2Fb")
		assertRedirect(t, nil, "/USER2/repo1/src/branch/master/README.md", "/user2/repo1/src/branch/master/README.md")
		assertRedirect(t, nil, "/user2/Repo1.rss", "/user2/repo1.rss")

		// canonical names are served directly
		MakeRequest(t, NewRequest(t, "GET", "/user2/repo1"), http.StatusOK)
		MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/issues"), http.StatusOK)

		// inaccessible private repositories must not be revealed by a redirect
		MakeRequest(t, NewRequest(t, "GET", "/user2/Repo2"), http.StatusNotFound)
		assertRedirect(t, loginUser(t, "user2"), "/user2/Repo2", "/user2/repo2")

		// go-get does not support redirects
		MakeRequest(t, NewRequest(t, "GET", "/User2/Repo1?go-get=1"), http.StatusOK)

		// git http requests are not redirected
		MakeRequest(t, NewRequest(t, "GET", "/User2/Repo1.git/info/refs"), http.StatusOK)
	})

	t.Run("UserAndOrg", func(t *testing.T) {
		assertRedirect(t, nil, "/User2", "/user2")
		assertRedirect(t, nil, "/User2?tab=stars", "/user2?tab=stars")
		assertRedirect(t, nil, "/ORG3", "/org3")
		assertRedirect(t, nil, "/Org3/-/projects", "/org3/-/projects")
		assertRedirect(t, nil, "/org/ORG3/members", "/org/org3/members")

		MakeRequest(t, NewRequest(t, "GET", "/user2"), http.StatusOK)
		MakeRequest(t, NewRequest(t, "GET", "/org/org3/members"), http.StatusOK)

		// private users must not be revealed by a redirect
		MakeRequest(t, NewRequest(t, "GET", "/User31"), http.StatusNotFound)
	})
}
