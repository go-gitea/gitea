// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
)

func TestActionsWorkflowListSortedByName(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, _ *url.URL) {
		user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})

		// the file tree lists them by path: a/zeta.yml, b/build.yml, c.yml, d.yml, e.yml, f.yml
		job := "on: workflow_dispatch\njobs: {check: {runs-on: ubuntu-latest, steps: [{run: echo hello}]}}\n"
		testCreateFileInBranch(t, user2, repo, createFileInBranchOptions{}, map[string]string{
			".gitea/workflows/a/zeta.yml":  "name: Zeta\n" + job,
			".gitea/workflows/b/build.yml": "name: build\n" + job,
			".gitea/workflows/c.yml":       job, // no name: shown, and sorted, as its file name
			".gitea/workflows/d.yml":       "name: Alpha\n" + job,
			".gitea/workflows/e.yml":       "name: Deploy 10\n" + job,
			".gitea/workflows/f.yml":       "name: Deploy 2\n" + job,
		})

		resp := MakeRequest(t, NewRequest(t, "GET", repo.Link()+"/actions"), http.StatusOK)
		var names []string
		NewHTMLParser(t, resp.Body).Find(`.flex-container-nav a.item[href*="workflow="] .gt-ellipsis`).Each(func(_ int, name *goquery.Selection) {
			names = append(names, strings.TrimSpace(name.Text()))
		})
		assert.Equal(t, []string{"Alpha", "build", "c.yml", "Deploy 2", "Deploy 10", "Zeta"}, names)
	})
}
