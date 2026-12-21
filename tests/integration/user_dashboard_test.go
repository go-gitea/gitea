// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"

	"gitea.dev/modules/test"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
)

func TestUserDashboardTabs(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	session := loginUser(t, "user2")

	page := func(link string) *HTMLDoc {
		return NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", link), http.StatusOK).Body)
	}
	overviewText := func(link string) string {
		return page(link).Find(".dashboard-overview").Text()
	}
	setTab := func(tab, redirectTo string, expectedStatus int) string {
		req := NewRequestWithValues(t, "POST", "/user/settings/dashboard_tab", map[string]string{"tab": tab, "redirect_to": redirectTo})
		return test.RedirectURL(session.MakeRequest(t, req, expectedStatus))
	}

	assert.Contains(t, overviewText("/"), "pull6")
	assert.Contains(t, overviewText("/org/org3/dashboard/team1"), "pull6")
	assert.Empty(t, overviewText("/?page=1"))
	assert.Empty(t, overviewText("/?year=2020"))
	assert.Equal(t, 1, page("/?year=2020").Find(".dashboard-navbar #heatmap-year-nav").Length())
	assert.Zero(t, page("/").Find("#heatmap-year-nav").Length())

	assert.Equal(t, "/org/org3/dashboard", setTab("activity", "/org/org3/dashboard", http.StatusSeeOther))
	setTab("invalid", "", http.StatusBadRequest)
	assert.Empty(t, overviewText("/"))
	assert.Equal(t, "/", setTab("overview", "https://example.com/", http.StatusSeeOther))
	assert.Contains(t, overviewText("/org/org3/dashboard"), "pull6")

	setDefaultTab := func(tab string, expectedStatus int) {
		session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/settings/appearance/dashboard_tab", map[string]string{"tab": tab}), expectedStatus)
	}
	setDefaultTab("invalid", http.StatusBadRequest)
	setDefaultTab("overview", http.StatusSeeOther)
	assert.Equal(t, "overview", page("/user/settings/appearance").Find(`form[action$="/dashboard_tab"] input[name=tab]`).AttrOr("value", ""))
	setTab("activity", "/", http.StatusSeeOther)
	assert.Empty(t, overviewText("/"))
	session = loginUser(t, "user2")
	assert.Contains(t, overviewText("/"), "pull6")
	setDefaultTab("", http.StatusSeeOther)
	session = loginUser(t, "user2")
	assert.Empty(t, overviewText("/"))

	assert.Equal(t, "/org/org3/pulls/team1", page("/org/org3/pulls/team1").Find(".dashboard-navbar a.active").AttrOr("href", ""))
	assert.Zero(t, page("/pulls").Find(".dashboard-navbar").Length())
}
