// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExploreUser(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	t.Run("Repos", func(t *testing.T) {
		req := NewRequest(t, "GET", "/explore/repos?q=TheKeyword&topic=1&language=TheLang")
		resp := MakeRequest(t, req, http.StatusOK)
		respStr := resp.Body.String()

		assert.Contains(t, respStr, `<input type="hidden" name="topic" value="true">`)
		assert.Contains(t, respStr, `<input type="hidden" name="language" value="TheLang">`)
		assert.Contains(t, respStr, `<input type="search" name="q" value="TheKeyword"`)
	})

	t.Run("Users", func(t *testing.T) {
		cases := []struct{ sortOrder, expected string }{
			{"", "?sort=newest&q="},
			{"newest", "?sort=newest&q="},
			{"oldest", "?sort=oldest&q="},
			{"alphabetically", "?sort=alphabetically&q="},
			{"reversealphabetically", "?sort=reversealphabetically&q="},
		}
		for _, c := range cases {
			req := NewRequest(t, "GET", "/explore/users?sort="+c.sortOrder)
			resp := MakeRequest(t, req, http.StatusOK)
			h := NewHTMLParser(t, resp.Body)
			href, _ := h.Find(`.ui.dropdown .menu a.active.item[href^="?sort="]`).Attr("href")
			assert.Equal(t, c.expected, href)
		}

		// these sort orders shouldn't be supported, to avoid leaking user activity
		cases404 := []string{
			"/explore/users?sort=lastlogin",
			"/explore/users?sort=reverselastlogin",
			"/explore/users?sort=leastupdate",
			"/explore/users?sort=reverseleastupdate",
		}
		for _, c := range cases404 {
			req := NewRequest(t, "GET", c).SetHeader("Accept", "text/html")
			MakeRequest(t, req, http.StatusNotFound)
		}
	})

	t.Run("MissingRepoOwner", func(t *testing.T) {
		owner := user_model.NewActionsUser()
		fork := &repo_model.Repository{
			OwnerID:   owner.ID,
			OwnerName: owner.Name,
			Name:      "orphaned-fork",
			LowerName: "orphaned-fork",
			IsFork:    true,
			ForkID:    1,
		}
		require.NoError(t, db.Insert(t.Context(), fork))

		session := loginUser(t, "user1")
		for _, path := range []string{
			"/explore/repos?q=" + fork.Name,
			"/user2/repo1/forks",
			"/-/admin/repos?q=" + fork.Name,
		} {
			resp := session.MakeRequest(t, NewRequest(t, "GET", path), http.StatusOK)
			assert.Contains(t, resp.Body.String(), `href="`+fork.Link()+`"`, path)
		}
	})
}
