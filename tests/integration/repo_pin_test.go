// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"strings"
	"testing"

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

	owner.MakeRequest(t, NewRequest(t, "POST", "/user2/repo1/action/pin"), http.StatusOK)
	owner.MakeRequest(t, NewRequest(t, "POST", "/org3/repo3/action/pin"), http.StatusOK)
	assertPinned(owner, "/user2", "/user2/repo1 /org3/repo3")
	assertPinned(emptyTestSession(t), "/user2", "/user2/repo1")

	owner.MakeRequest(t, NewRequest(t, "POST", "/user2/repo1/action/pin?org=true"), http.StatusNotFound)
	member.MakeRequest(t, NewRequest(t, "POST", "/org3/repo3/action/pin?org=true"), http.StatusNotFound)
	owner.MakeRequest(t, NewRequest(t, "POST", "/org3/repo3/action/pin?org=true"), http.StatusOK)
	assertPinned(member, "/org3", "/org3/repo3")
	assertPinned(emptyTestSession(t), "/org3", "")
	member.MakeRequest(t, NewRequest(t, "POST", "/org3/repo3/action/unpin?org=true"), http.StatusNotFound)
	owner.MakeRequest(t, NewRequest(t, "POST", "/org3/repo3/action/unpin?org=true"), http.StatusOK)
	assertPinned(owner, "/org3", "")
}
