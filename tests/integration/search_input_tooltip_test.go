// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"

	"gitea.dev/modules/translation"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
)

func TestSearchInputTooltip(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	session := loginUser(t, "user2")
	locale := translation.NewLocale("en-US")

	assertTooltips := func(t *testing.T, link, inputTooltip, buttonTooltip string) {
		resp := session.MakeRequest(t, NewRequest(t, "GET", link), http.StatusOK)
		doc := NewHTMLParser(t, resp.Body)
		input := doc.Find(`input[type="search"][name="q"]`)
		assert.Equal(t, 1, input.Length())
		v, exists := input.Attr("data-tooltip-content")
		assert.Equal(t, inputTooltip != "", exists)
		assert.Equal(t, inputTooltip, v)
		button := input.Parent().Find(`button[type="submit"]`)
		assert.Equal(t, 1, button.Length())
		v, exists = button.Attr("data-tooltip-content")
		assert.Equal(t, buttonTooltip != "", exists)
		assert.Equal(t, buttonTooltip, v)
	}

	t.Run("Tags", func(t *testing.T) {
		tooltip := locale.TrString("search.tag_tooltip")
		assertTooltips(t, "/user2/repo1/tags", tooltip, tooltip)
	})
	t.Run("Commits", func(t *testing.T) {
		tooltip := locale.TrString("repo.commits.search.tooltip")
		assertTooltips(t, "/user2/repo1/commits/branch/master", tooltip, tooltip)
	})
	t.Run("DashboardIssues", func(t *testing.T) {
		// the "Go to" tooltip only describes the button, it must not be shown on the search field
		assertTooltips(t, "/issues", "", locale.TrString("explore.go_to"))
	})
	t.Run("NoTooltip", func(t *testing.T) {
		assertTooltips(t, "/user2/repo1/branches", "", "")
	})
}
