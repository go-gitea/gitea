// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"

	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
)

func TestUserDashboardTabs(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	session := loginUser(t, "user2")

	page := func(t *testing.T, url string) *HTMLDoc {
		return NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", url), http.StatusOK).Body)
	}
	overviewText := func(t *testing.T, url string) string {
		return page(t, url).Find(".dashboard-overview").Text()
	}

	assert.Contains(t, overviewText(t, "/"), "pull6")
	assert.Contains(t, overviewText(t, "/org/org3/dashboard/team1"), "pull6")
	assert.Empty(t, overviewText(t, "/?page=1"))
	assert.Empty(t, overviewText(t, "/?tab=activity"))
	assert.Empty(t, overviewText(t, "/org/org3/dashboard"))
	assert.Contains(t, overviewText(t, "/?tab=overview"), "pull6")

	assert.Equal(t, "/org/org3/pulls/team1", page(t, "/org/org3/pulls/team1").Find(".dashboard-navbar a.active").AttrOr("href", ""))
	assert.Zero(t, page(t, "/pulls").Find(".dashboard-navbar").Length())
}
