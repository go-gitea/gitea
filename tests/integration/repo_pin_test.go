// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"strings"
	"testing"

	auth_model "gitea.dev/models/auth"
	api "gitea.dev/modules/structs"
	"gitea.dev/tests"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
)

func TestRepoPin(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	owner := loginUser(t, "user2") // owns org3
	member := loginUser(t, "user4")
	assertPinned := func(session *TestSession, profile, links string) {
		t.Helper()
		doc := NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", profile), http.StatusOK).Body)
		assert.Equal(t, links, strings.Join(doc.Find(".pinned-repos a.name").Map(func(_ int, link *goquery.Selection) string {
			return link.AttrOr("href", "")
		}), " "))
	}

	ownerToken := getTokenForLoggedInUser(t, owner, auth_model.AccessTokenScopeReadUser, auth_model.AccessTokenScopeReadRepository)
	memberToken := getTokenForLoggedInUser(t, member, auth_model.AccessTokenScopeReadOrganization)
	assertAPIPinned := func(token, path, total string, fullNames ...string) {
		t.Helper()
		resp := MakeRequest(t, NewRequest(t, "GET", "/api/v1"+path).AddTokenAuth(token), http.StatusOK)
		var pinned []string
		for _, repo := range DecodeJSON(t, resp, []*api.Repository{}) {
			pinned = append(pinned, repo.FullName)
		}
		assert.Equal(t, fullNames, pinned)
		assert.Equal(t, total, resp.Header().Get("X-Total-Count"))
	}

	owner.MakeRequest(t, NewRequest(t, "POST", "/user2/repo1/action/pin"), http.StatusOK)
	owner.MakeRequest(t, NewRequest(t, "POST", "/org3/repo3/action/pin"), http.StatusOK)
	assertPinned(owner, "/user2", "/user2/repo1 /org3/repo3")
	assertPinned(emptyTestSession(t), "/user2", "/user2/repo1")
	owner.MakeRequest(t, NewRequest(t, "POST", "/user2/repo2/action/pin"), http.StatusOK)
	assertAPIPinned(ownerToken, "/users/user2/pinned", "3", "user2/repo1", "org3/repo3", "user2/repo2")
	assertAPIPinned(ownerToken, "/users/user2/pinned?page=2&limit=1", "3", "org3/repo3")
	assertAPIPinned("", "/users/user2/pinned", "1", "user2/repo1")

	owner.MakeRequest(t, NewRequest(t, "POST", "/user2/repo2/action/move_pin?position=1"), http.StatusOK)
	assertPinned(owner, "/user2", "/user2/repo2 /user2/repo1 /org3/repo3")
	for session, handles := range map[*TestSession]int{owner: 3, member: 0} {
		doc := NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", "/user2"), http.StatusOK).Body)
		assert.Equal(t, handles, doc.Find(".pinned-repos .drag-handle").Length())
	}
	assertAPIPinned(ownerToken, "/users/user2/pinned", "3", "user2/repo2", "user2/repo1", "org3/repo3")

	owner.MakeRequest(t, NewRequest(t, "POST", "/user2/repo1/action/pin?org=true"), http.StatusNotFound)
	member.MakeRequest(t, NewRequest(t, "POST", "/org3/repo3/action/pin?org=true"), http.StatusNotFound)
	owner.MakeRequest(t, NewRequest(t, "POST", "/org3/repo3/action/pin?org=true"), http.StatusOK)
	assertPinned(member, "/org3", "/org3/repo3")
	assertPinned(emptyTestSession(t), "/org3", "")
	assertAPIPinned(memberToken, "/orgs/org3/pinned", "1", "org3/repo3")
	assertAPIPinned("", "/orgs/org3/pinned", "0")
	member.MakeRequest(t, NewRequest(t, "POST", "/org3/repo3/action/move_pin?org=true&position=1"), http.StatusNotFound)
	member.MakeRequest(t, NewRequest(t, "POST", "/org3/repo3/action/unpin?org=true"), http.StatusNotFound)
	owner.MakeRequest(t, NewRequest(t, "POST", "/org3/repo3/action/unpin?org=true"), http.StatusOK)
	assertPinned(owner, "/org3", "")
}
