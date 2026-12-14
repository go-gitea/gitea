// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func assertUserDeleted(t *testing.T, userID int64) {
	unittest.AssertNotExistsBean(t, &user_model.User{ID: userID})
	unittest.AssertNotExistsBean(t, &user_model.Follow{UserID: userID})
	unittest.AssertNotExistsBean(t, &user_model.Follow{FollowID: userID})
	unittest.AssertNotExistsBean(t, &repo_model.Repository{OwnerID: userID})
	unittest.AssertNotExistsBean(t, &access_model.Access{UserID: userID})
	unittest.AssertNotExistsBean(t, &organization.OrgUser{UID: userID})
	unittest.AssertNotExistsBean(t, &issues_model.IssueUser{UID: userID})
	unittest.AssertNotExistsBean(t, &organization.TeamUser{UID: userID})
	unittest.AssertNotExistsBean(t, &repo_model.Star{UID: userID})
}

func TestUserDeleteAccount(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	t.Run("StillOwnRepos", func(t *testing.T) {
		session := loginUser(t, "user2")
		urlStr := "/user/settings/account/delete?password=" + userPassword
		req := NewRequest(t, "POST", urlStr)
		resp := session.MakeRequest(t, req, http.StatusBadRequest)
		assert.NotEmpty(t, test.ParseJSONError(resp.Body.Bytes()).ErrorMessage)
		// user should not have been deleted, because the user still owns repos
		unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	})

	t.Run("Delete", func(t *testing.T) {
		session := loginUser(t, "user8")
		issueURL := testNewIssue(t, session, "user2", "repo1", "Deleted account issue", "Issue from the deleted account")
		testIssueAddComment(t, session, issueURL, "Comment from the deleted account", "")

		urlStr := "/user/settings/account/delete?password=" + userPassword
		req := NewRequest(t, "POST", urlStr)
		resp := session.MakeRequest(t, req, http.StatusOK)
		assert.NotEmpty(t, test.ParseJSONRedirect(resp.Body.Bytes()).Redirect)

		resp = MakeRequest(t, NewRequest(t, http.MethodGet, issueURL), http.StatusOK)
		htmlDoc := NewHTMLParser(t, resp.Body)
		issueAuthor := htmlDoc.Find(".issue-title-meta .time-desc").Text()

		assert.Contains(t, issueAuthor, "by Deleted User")
		assert.NotContains(t, issueAuthor, "Ghost")
		authorLinks := htmlDoc.Find(".comment-header-left a.tw-font-semibold")
		require.Equal(t, 2, authorLinks.Length())
		for authorIndex := range authorLinks.Length() {
			assert.Equal(t, "Deleted User", authorLinks.Eq(authorIndex).Text())
			assert.False(t, authorLinks.Eq(authorIndex).Is("[href]"))
		}

		resp = MakeRequest(t, NewRequest(t, http.MethodGet, "/api/v1/repos"+issueURL), http.StatusOK)
		apiIssue := DecodeJSON(t, resp, &api.Issue{})
		assert.Equal(t, user_model.GhostUserID, apiIssue.Poster.ID)
		assert.Equal(t, "Ghost", apiIssue.Poster.UserName)

		resp = MakeRequest(t, NewRequest(t, http.MethodGet, "/api/v1/repos"+issueURL+"/comments"), http.StatusOK)
		apiComments := DecodeJSON(t, resp, []*api.Comment{})
		require.Len(t, apiComments, 1)
		assert.Equal(t, user_model.GhostUserID, apiComments[0].Poster.ID)
		assert.Equal(t, "Ghost", apiComments[0].Poster.UserName)

		assertUserDeleted(t, 8)
		unittest.CheckConsistencyFor(t, &user_model.User{})
	})
}
