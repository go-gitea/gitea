// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"
	"gitea.dev/tests"

	"github.com/PuerkitoBio/goquery"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadOnlyMirrorRejectsIssueWrites(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	_, err := db.GetEngine(t.Context()).ID(repo.ID).Cols("is_mirror").Update(&repo_model.Repository{IsMirror: true})
	require.NoError(t, err)
	require.NoError(t, db.Insert(t.Context(), &repo_model.Mirror{RepoID: repo.ID, SyncIssues: true, SyncTopics: true}))

	token := getUserToken(t, owner.Name, auth_model.AccessTokenScopeWriteIssue, auth_model.AccessTokenScopeWriteRepository)
	apiURL := func(format string, args ...any) string {
		return fmt.Sprintf("/api/v1/repos/%s/%s", owner.Name, repo.Name) + fmt.Sprintf(format, args...)
	}

	t.Run("API", func(t *testing.T) {
		for _, req := range []*RequestWrapper{
			NewRequestWithJSON(t, "POST", apiURL("/issues"), &api.CreateIssueOption{Title: "local"}),
			NewRequestWithJSON(t, "POST", apiURL("/issues/1/comments"), &api.CreateIssueCommentOption{Body: "local"}),
			NewRequestWithJSON(t, "PATCH", apiURL("/issues/1"), &api.EditIssueOption{Title: "local"}),
			NewRequestWithJSON(t, "POST", apiURL("/issues/1/reactions"), &api.EditReactionOption{Reaction: "+1"}),
			NewRequestWithJSON(t, "POST", apiURL("/labels"), &api.CreateLabelOption{Name: "local", Color: "#000000"}),
			NewRequestWithJSON(t, "POST", apiURL("/milestones"), &api.CreateMilestoneOption{Title: "local"}),
			NewRequestWithJSON(t, "PUT", apiURL("/topics"), &api.RepoTopicOptions{Topics: []string{"local"}}),
			NewRequest(t, "PUT", apiURL("/topics/local")),
			NewRequest(t, "DELETE", apiURL("/topics/golang")),
		} {
			MakeRequest(t, req.AddTokenAuth(token), http.StatusLocked)
		}

		MakeRequest(t, NewRequest(t, "GET", apiURL("/issues/1")).AddTokenAuth(token), http.StatusOK)
		MakeRequest(t, NewRequest(t, "GET", apiURL("/topics")).AddTokenAuth(token), http.StatusOK)
		// watching a mirrored issue only changes the doer's own state
		MakeRequest(t, NewRequest(t, "PUT", apiURL("/issues/1/subscriptions/%s", owner.Name)).AddTokenAuth(token), http.StatusCreated)
	})

	t.Run("Web", func(t *testing.T) {
		session := loginUser(t, owner.Name)
		issueURL := fmt.Sprintf("/%s/%s/issues/1", owner.Name, repo.Name)
		session.MakeRequest(t, NewRequestWithValues(t, "POST", issueURL+"/comments", map[string]string{"content": "local"}), http.StatusNotFound)
		session.MakeRequest(t, NewRequestWithValues(t, "POST", issueURL+"/title", map[string]string{"title": "local"}), http.StatusNotFound)
		session.MakeRequest(t, NewRequestWithValues(t, "POST", fmt.Sprintf("/%s/%s/topics", owner.Name, repo.Name), map[string]string{"topics": "local"}), http.StatusNotFound)
		session.MakeRequest(t, NewRequest(t, "GET", issueURL), http.StatusOK)
		home := NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", fmt.Sprintf("/%s/%s", owner.Name, repo.Name)), http.StatusOK).Body)
		assert.Zero(t, home.doc.Find("#manage_topic").Length(), "synced topics are not editable")
		// a local pull request opened through the compare page would take a number the sync owns
		session.MakeRequest(t, NewRequestWithValues(t, "POST", fmt.Sprintf("/%s/%s/compare/master...branch2", owner.Name, repo.Name), map[string]string{"title": "local"}), http.StatusNotFound)
		unittest.AssertNotExistsBean(t, &issues_model.Issue{RepoID: repo.ID, Title: "local"})
		// a mirror has no pull request context, so the list must not try to offer creation or compare
		pulls := NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", fmt.Sprintf("/%s/%s/pulls", owner.Name, repo.Name)), http.StatusOK).Body)
		assert.Zero(t, pulls.doc.Find(".issue-list-new").Length(), "read-only mirrors offer no new or compare button")
		session.MakeRequest(t, NewRequestWithValues(t, "POST", issueURL+"/watch", map[string]string{"watch": "1"}), http.StatusOK)
		// marking files viewed is the viewer's own state: offered, while reviewing is not
		files := NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", fmt.Sprintf("/%s/%s/pulls/3/files", owner.Name, repo.Name)), http.StatusOK).Body)
		assert.Positive(t, files.doc.Find(".viewed-file-form").Length(), "the Viewed checkbox stays on mirrored pull requests")
		assert.Zero(t, files.doc.Find(".review-box-button").Length(), "no review on a mirrored pull request")

		// a pull request synced from a fork shows its owner:branch, not the mirror's own branch of that name
		_, err := db.GetEngine(t.Context()).ID(repo.ID).Cols("original_url").Update(&repo_model.Repository{OriginalURL: "https://github.com/upstream-owner/repo1"})
		require.NoError(t, err)
		_, err = db.GetEngine(t.Context()).Where("issue_id = ?", 3).Cols("head_repo_owner").Update(&issues_model.PullRequest{HeadRepoOwner: "alice"})
		require.NoError(t, err)
		list := NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", fmt.Sprintf("/%s/%s/pulls", owner.Name, repo.Name)), http.StatusOK).Body)
		forkHead := list.doc.Find(".branch").FilterFunction(func(_ int, s *goquery.Selection) bool {
			return strings.Contains(s.Text(), "alice:branch2")
		})
		assert.Equal(t, 1, forkHead.Length())
		assert.Zero(t, forkHead.Find("a").Length(), "no link to the mirror's own branch2")
		view := session.MakeRequest(t, NewRequest(t, "GET", fmt.Sprintf("/%s/%s/pulls/3", owner.Name, repo.Name)), http.StatusOK).Body.String()
		assert.Contains(t, view, "alice:branch2")
		assert.NotContains(t, view, fmt.Sprintf(`href="/%s/%s/src/branch/branch2"`, owner.Name, repo.Name))
	})

	t.Run("TopicsEditableWithoutSyncTopics", func(t *testing.T) {
		_, err := db.GetEngine(t.Context()).Where("repo_id = ?", repo.ID).Cols("sync_topics").Update(&repo_model.Mirror{SyncTopics: false})
		require.NoError(t, err)
		MakeRequest(t, NewRequest(t, "PUT", apiURL("/topics/local")).AddTokenAuth(token), http.StatusNoContent)
		MakeRequest(t, NewRequestWithJSON(t, "POST", apiURL("/issues"), &api.CreateIssueOption{Title: "local"}).AddTokenAuth(token), http.StatusLocked)
		session := loginUser(t, owner.Name)
		home := NewHTMLParser(t, session.MakeRequest(t, NewRequest(t, "GET", fmt.Sprintf("/%s/%s", owner.Name, repo.Name)), http.StatusOK).Body)
		assert.Equal(t, 1, home.doc.Find("#manage_topic").Length(), "unsynced topics stay editable")
	})
}
