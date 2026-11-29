// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"net/url"
	"testing"

	"gitea.dev/modules/test"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
)

func TestUserDashboardTabs(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	session := loginUser(t, "user2")

	overviewText := func(t *testing.T, url string) string {
		return NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", url), http.StatusOK).Body).Find(".dashboard-overview").Text()
	}
	setTab := func(t *testing.T, tab, redirectTo string, expectedStatus int) string {
		req := NewRequest(t, "POST", "/user/settings/dashboard_tab?tab="+tab+"&redirect_to="+url.QueryEscape(redirectTo))
		return test.RedirectURL(session.MakeRequest(t, req, expectedStatus))
	}

	assert.Contains(t, overviewText(t, "/"), "pull6")
	assert.Contains(t, overviewText(t, "/org/org3/dashboard/team1"), "pull6")
	assert.Empty(t, overviewText(t, "/?page=1"))
	assert.Empty(t, overviewText(t, "/?tab=activity"))

	assert.Equal(t, "/org/org3/dashboard", setTab(t, "activity", "/org/org3/dashboard", http.StatusOK))
	setTab(t, "invalid", "", http.StatusBadRequest)
	assert.Empty(t, overviewText(t, "/"))
	assert.Empty(t, overviewText(t, "/org/org3/dashboard"))
	assert.Contains(t, overviewText(t, "/?tab=overview"), "pull6")

	assert.Equal(t, "/", setTab(t, "overview", "https://example.com/", http.StatusOK))
	assert.NotEmpty(t, overviewText(t, "/"))
}
