// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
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

func TestActionsPinnedWorkflows(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, _ *url.URL) {
		user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		session := loginUser(t, user2.Name)

		const job = "on: workflow_dispatch\njobs: {check: {runs-on: ubuntu-latest, steps: [{run: echo}]}}\n"
		testCreateFileInBranch(t, user2, repo, createFileInBranchOptions{}, map[string]string{
			".gitea/workflows/a.yml":        "name: Alpha\n" + job,
			".gitea/workflows/b.yml":        "name: Beta\n" + job,
			".gitea/workflows/c.yml":        "name: Gamma\n" + job,
			".gitea/scoped_workflows/b.yml": "name: Scoped Beta\n" + job,
			".gitea/scoped_workflows/d.yml": "name: Scoped Delta\n" + job,
		})
		session.MakeRequest(t, NewRequestWithValues(t, "POST", "/user/settings/actions/scoped-workflows/add", map[string]string{"repo_name": repo.Name}), http.StatusOK)

		post := func(session *TestSession, action, workflow string, sourceRepoID int64, status int) {
			session.MakeRequest(t, NewRequest(t, "POST", fmt.Sprintf("%s/actions/%s?workflow=%s&scoped_workflow_source_repo_id=%d", repo.Link(), action, workflow, sourceRepoID)), status)
		}
		assertSidebar := func(listed, grouped string) {
			t.Helper()
			doc := NewHTMLParser(t, MakeRequest(t, NewRequest(t, "GET", repo.Link()+"/actions"), http.StatusOK).Body)
			names := func(parent string) string {
				return strings.Join(doc.Find(".flex-container-nav "+parent+` > a[href*="?workflow="] .gt-ellipsis`).Map(func(_ int, s *goquery.Selection) string { return s.Text() }), ", ")
			}
			assert.Equal(t, listed, names(".menu"))
			assert.Equal(t, grouped, names("details"))
			assert.Equal(t, grouped == "", doc.Find(".flex-container-nav details").Length() == 0)
		}
		assertSidebar("Alpha, Beta, Gamma", "Scoped Beta, Scoped Delta")

		// pinned workflows move to the top in list order, a pin without a workflow file is not shown
		post(session, "pin", "c.yml", 0, http.StatusOK)
		post(session, "pin", "b.yml", 0, http.StatusOK)
		post(session, "pin", "missing.yml", 0, http.StatusOK)
		assertSidebar("Beta, Gamma, Alpha", "Scoped Beta, Scoped Delta")
		post(session, "pin", "b.yml", repo.ID, http.StatusOK)
		assertSidebar("Scoped Beta, Beta, Gamma, Alpha", "Scoped Delta")
		post(session, "unpin", "b.yml", 0, http.StatusOK)
		assertSidebar("Scoped Beta, Gamma, Alpha, Beta", "Scoped Delta")
		post(session, "pin", "d.yml", repo.ID, http.StatusOK)
		assertSidebar("Scoped Beta, Scoped Delta, Gamma, Alpha, Beta", "")
		post(loginUser(t, "user4"), "pin", "a.yml", 0, http.StatusNotFound)

		menuAction := func(session *TestSession, query string) string {
			doc := NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", repo.Link()+"/actions?"+query), http.StatusOK).Body)
			return doc.Find(`.link-action[data-url*="pin?workflow="]`).AttrOr("data-url", "")
		}
		assert.Equal(t, repo.Link()+"/actions/pin?workflow=a.yml&scoped_workflow_source_repo_id=0", menuAction(session, "workflow=a.yml"))
		assert.Equal(t, repo.Link()+"/actions/unpin?workflow=c.yml&scoped_workflow_source_repo_id=0", menuAction(session, "workflow=c.yml"))
		assert.Equal(t, repo.Link()+"/actions/unpin?workflow=b.yml&scoped_workflow_source_repo_id=1", menuAction(session, "workflow=b.yml&scoped_workflow_source_repo_id=1"))
		assert.Empty(t, menuAction(session, "workflow=missing.yml"))
		assert.Empty(t, menuAction(session, "workflow=d.yml")) // only listed as a scoped workflow
		assert.Empty(t, menuAction(session, "workflow=a.yml&scoped_workflow_source_repo_id=1"))
		assert.Empty(t, menuAction(loginUser(t, "user4"), "workflow=a.yml"))
	})
}
