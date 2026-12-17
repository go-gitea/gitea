// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
)

func TestActionsWorkflowListSortedByName(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, _ *url.URL) {
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		session := loginUser(t, user.Name)
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository, auth_model.AccessTokenScopeWriteUser)
		repo := createActionsTestRepo(t, token, "workflow-list-sort", false)

		// created in path order, which is the order the file tree lists them in
		for _, workflowFile := range []struct{ path, name string }{
			{"a/zeta.yml", "Zeta"},
			{"b/build.yml", "build"},
			{"c.yml", ""}, // no name: shown, and sorted, as its file name
			{"d.yml", "Alpha"},
		} {
			content := "on: workflow_dispatch\njobs: {check: {runs-on: ubuntu-latest, steps: [{run: echo hello}]}}\n"
			if workflowFile.name != "" {
				content = "name: " + workflowFile.name + "\n" + content
			}
			createWorkflowFile(t, token, user.Name, repo.Name, ".gitea/workflows/"+workflowFile.path,
				getWorkflowCreateFileOptions(user, repo.DefaultBranch, "add "+workflowFile.path, content))
		}

		resp := session.MakeRequest(t, NewRequest(t, "GET", fmt.Sprintf("/%s/%s/actions", user.Name, repo.Name)), http.StatusOK)
		var names []string
		NewHTMLParser(t, resp.Body).Find(`.flex-container-nav a.item[href*="workflow="] .gt-ellipsis`).Each(func(_ int, name *goquery.Selection) {
			names = append(names, strings.TrimSpace(name.Text()))
		})
		assert.Equal(t, []string{"Alpha", "build", "c.yml", "Zeta"}, names)
	})
}
