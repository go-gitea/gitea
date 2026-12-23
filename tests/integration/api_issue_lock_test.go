// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPILockIssue(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	t.Run("Lock", func(t *testing.T) {
		issueBefore := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
		assert.False(t, issueBefore.IsLocked)
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: issueBefore.RepoID})
		owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
		urlStr := fmt.Sprintf("/api/v1/repos/%s/%s/issues/%d/lock", owner.Name, repo.Name, issueBefore.Index)

		session := loginUser(t, owner.Name)
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteIssue)

		// check lock issue
		req := NewRequestWithJSON(t, "PUT", urlStr, api.LockIssueOption{Reason: "Spam"}).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)
		issueAfter := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
		assert.True(t, issueAfter.IsLocked)

		// check with other user
		user34 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 34})
		session34 := loginUser(t, user34.Name)
		token34 := getTokenForLoggedInUser(t, session34, auth_model.AccessTokenScopeAll)
		req = NewRequestWithJSON(t, "PUT", urlStr, api.LockIssueOption{Reason: "Spam"}).AddTokenAuth(token34)
		MakeRequest(t, req, http.StatusForbidden)
	})

	t.Run("Unlock", func(t *testing.T) {
		issueBefore := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: issueBefore.RepoID})
		owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
		urlStr := fmt.Sprintf("/api/v1/repos/%s/%s/issues/%d/lock", owner.Name, repo.Name, issueBefore.Index)

		session := loginUser(t, owner.Name)
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteIssue)

		lockReq := NewRequestWithJSON(t, "PUT", urlStr, api.LockIssueOption{Reason: "Spam"}).AddTokenAuth(token)
		MakeRequest(t, lockReq, http.StatusNoContent)

		// check unlock issue
		req := NewRequest(t, "DELETE", urlStr).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)
		issueAfter := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 1})
		assert.False(t, issueAfter.IsLocked)

		// check with other user
		user34 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 34})
		session34 := loginUser(t, user34.Name)
		token34 := getTokenForLoggedInUser(t, session34, auth_model.AccessTokenScopeAll)
		req = NewRequest(t, "DELETE", urlStr).AddTokenAuth(token34)
		MakeRequest(t, req, http.StatusForbidden)
	})

	t.Run("PosterCannotEdit", func(t *testing.T) {
		posterSession := loginUser(t, "user5")
		posterToken := getTokenForLoggedInUser(t, posterSession, auth_model.AccessTokenScopeWriteIssue)
		ownerToken := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteIssue)
		resp := MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/repos/user2/repo1/issues", &api.CreateIssueOption{Title: "before"}).AddTokenAuth(posterToken), http.StatusCreated)
		issue := DecodeJSON(t, resp, &api.Issue{})
		apiURL := fmt.Sprintf("/api/v1/repos/user2/repo1/issues/%d", issue.Index)
		webURL := fmt.Sprintf("/user2/repo1/issues/%d", issue.Index)

		assertEdit := func(t *testing.T, apiStatus, webStatus int) {
			MakeRequest(t, NewRequestWithJSON(t, "PATCH", apiURL, &api.EditIssueOption{Title: "after"}).AddTokenAuth(posterToken), apiStatus)
			for path, form := range map[string]map[string]string{
				"/title":         {"title": "after"},
				"/content":       {"content": "after", "content_version": "0"},
				"/ref":           {"ref": "refs/heads/master"},
				"/time_estimate": {"time_estimate": "1h"},
			} {
				posterSession.MakeRequest(t, NewRequestWithValues(t, "POST", webURL+path, form), webStatus)
			}
		}
		history := &issues_model.ContentHistory{PosterID: 5, IssueID: issue.ID, ContentText: "original"}
		require.NoError(t, db.Insert(t.Context(), history))
		assertDeleteHistory := func(t *testing.T, status int) {
			req := NewRequestWithValues(t, "POST", webURL+"/content-history/soft-delete", map[string]string{"history_id": strconv.FormatInt(history.ID, 10)})
			posterSession.MakeRequest(t, req, status)
			assert.Equal(t, status == http.StatusOK, unittest.AssertExistsAndLoadBean(t, &issues_model.ContentHistory{ID: history.ID}).IsDeleted)
		}
		stopwatch := func(t *testing.T, action string, status int) {
			posterSession.MakeRequest(t, NewRequest(t, "POST", webURL+"/times/stopwatch/"+action), status)
		}
		assertControls := func(t *testing.T, visible bool) {
			doc := NewHTMLParser(t, posterSession.MakeRequest(t, NewRequest(t, "GET", webURL), http.StatusOK).Body)
			for _, selector := range []string{"#issue-title-edit-show", "[data-can-edit]", "[data-global-click=onConvContentEdit]", "[data-url-update-issueref]", "[data-modal='#issue-time-set-estimate-modal']"} {
				AssertHTMLElement(t, doc, selector, visible)
			}
			AssertHTMLElement(t, doc, ".issue-stop-time", true)
		}
		MakeRequest(t, NewRequestWithJSON(t, "POST", apiURL+"/comments", &api.CreateIssueCommentOption{Body: "comment"}).AddTokenAuth(posterToken), http.StatusCreated)
		stopwatch(t, "start", http.StatusOK)
		assertControls(t, true)
		MakeRequest(t, NewRequestWithJSON(t, "PUT", apiURL+"/lock", api.LockIssueOption{Reason: "Spam"}).AddTokenAuth(ownerToken), http.StatusNoContent)
		assertControls(t, false)
		stopwatch(t, "stop", http.StatusOK)
		assertEdit(t, http.StatusForbidden, http.StatusForbidden)
		assertDeleteHistory(t, http.StatusForbidden)
		MakeRequest(t, NewRequestWithJSON(t, "POST", apiURL+"/times", &api.AddTimeOption{Time: 1}).AddTokenAuth(posterToken), http.StatusForbidden)
		MakeRequest(t, NewRequest(t, "POST", apiURL+"/assets").AddTokenAuth(posterToken), http.StatusForbidden)
		assert.Equal(t, "before", unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: issue.ID}).Title)

		MakeRequest(t, NewRequest(t, "DELETE", apiURL+"/lock").AddTokenAuth(ownerToken), http.StatusNoContent)
		assertEdit(t, http.StatusCreated, http.StatusOK)
		assertDeleteHistory(t, http.StatusOK)

		// without the time tracker, a running stopwatch can only be canceled
		stopwatch(t, "start", http.StatusOK)
		issuesUnit := unittest.AssertExistsAndLoadBean(t, &repo_model.RepoUnit{RepoID: 1, Type: unit.TypeIssues})
		issuesUnit.IssuesConfig().EnableTimetracker = false
		require.NoError(t, repo_model.UpdateRepoUnitConfig(t.Context(), issuesUnit))
		stopwatch(t, "stop", http.StatusNotFound)
		stopwatch(t, "cancel", http.StatusOK)
		issuesUnit.IssuesConfig().EnableTimetracker = true
		require.NoError(t, repo_model.UpdateRepoUnitConfig(t.Context(), issuesUnit))
	})

	t.Run("PullPosterCannotSetAllowEdits", func(t *testing.T) {
		pull := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 8}) // user12/repo10#1 from user13/repo11
		pull.PosterID = 13
		require.NoError(t, issues_model.UpdateIssueCols(t.Context(), pull, "poster_id"))
		posterSession := loginUser(t, "user13")
		for _, locked := range []bool{true, false} {
			pull.IsLocked = locked
			require.NoError(t, issues_model.UpdateIssueCols(t.Context(), pull, "is_locked"))
			req := NewRequestWithValues(t, "POST", "/user12/repo10/pulls/1/set_allow_maintainer_edit", map[string]string{"allow_maintainer_edit": "true"})
			posterSession.MakeRequest(t, req, util.Iif(locked, http.StatusForbidden, http.StatusOK))
			assert.Equal(t, !locked, unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: pull.ID}).AllowMaintainerEdit)
		}
	})

	t.Run("DoerOnOrganizationRepo", func(t *testing.T) {
		// the lock and unlock comments are posted by the signed-in user, not by the organization owning the repository
		issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: 6})
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: issue.RepoID})
		org := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
		require.True(t, org.IsOrganization())
		doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "user2"}) // an owner of the organization
		session := loginUser(t, doer.Name)
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteIssue, auth_model.AccessTokenScopeWriteRepository)
		urlStr := fmt.Sprintf("/api/v1/repos/%s/%s/issues/%d/lock", org.Name, repo.Name, issue.Index)

		req := NewRequestWithJSON(t, "PUT", urlStr, api.LockIssueOption{Reason: "Spam"}).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)
		lockComment := unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: issue.ID, Type: issues_model.CommentTypeLock})
		assert.Equal(t, doer.ID, lockComment.PosterID)

		req = NewRequest(t, "DELETE", urlStr).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)
		unlockComment := unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: issue.ID, Type: issues_model.CommentTypeUnlock})
		assert.Equal(t, doer.ID, unlockComment.PosterID)
	})
}
