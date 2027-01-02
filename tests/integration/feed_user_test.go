// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	activities_model "gitea.dev/models/activities"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	unit_model "gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	repo_service "gitea.dev/services/repository"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RSS is a struct to unmarshal RSS feeds test only
type RSS struct {
	Channel struct {
		Title       string `xml:"title"`
		Link        string `xml:"link"`
		Description string `xml:"description"`
		PubDate     string `xml:"pubDate"`
		Items       []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			Description string `xml:"description"`
			PubDate     string `xml:"pubDate"`
		} `xml:"item"`
	} `xml:"channel"`
}

func TestFeedUser(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	resp := MakeRequest(t, NewRequest(t, "GET", "/user2.atom"), http.StatusOK)
	assert.Contains(t, resp.Body.String(), `<feed xmlns="http://www.w3.org/2005/Atom"`)

	resp = MakeRequest(t, NewRequest(t, "GET", "/user2.rss"), http.StatusOK)
	assert.Contains(t, resp.Body.String(), `<rss version="2.0"`)
	var rss RSS
	assert.NoError(t, xml.Unmarshal(resp.Body.Bytes(), &rss))
	assert.Contains(t, rss.Channel.Link, "/user2")
	assert.NotEmpty(t, rss.Channel.PubDate)

	session := loginUser(t, "user2")
	readUser := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadUser, auth_model.AccessTokenScopeReadIssue)
	for _, tc := range []struct {
		link, accept, token, privateMarker string
		visible                            bool
	}{
		{"/user2.rss", "", readUser, "user2/repo2", true},
		{"/user2", "application/rss+xml", readUser, "user2/repo2", true},
		{"/user2.rss", "", getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadUser, auth_model.AccessTokenScopePublicOnly), "user2/repo2", false},
		{"/org3.rss", "", getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadOrganization), "org3/repo3", true},
		{"/user2?tab=activity", "", getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeAll), "user2/repo2", false},
	} {
		req := NewRequest(t, "GET", tc.link).SetHeader("Accept", tc.accept).AddBasicAuth("user2", tc.token)
		assert.Equal(t, tc.visible, strings.Contains(MakeRequest(t, req, http.StatusOK).Body.String(), tc.privateMarker), tc.link)
	}
	readPackage := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadPackage)
	for _, link := range []string{"/user2.rss", "/org3.rss"} {
		MakeRequest(t, NewRequest(t, "GET", link).AddBasicAuth("user2", readPackage), http.StatusForbidden)
	}

	t.Run("Repo", func(t *testing.T) {
		t.Run("RSS", func(t *testing.T) {
			req := NewRequest(t, "GET", "/user2/repo1.rss")
			resp := MakeRequest(t, req, http.StatusOK)

			data := resp.Body.String()
			assert.Contains(t, data, `<rss version="2.0"`)

			var rss RSS
			err := xml.Unmarshal(resp.Body.Bytes(), &rss)
			assert.NoError(t, err)
			assert.Contains(t, rss.Channel.Link, "/user2/repo1")
			assert.NotEmpty(t, rss.Channel.PubDate)
			assert.Len(t, rss.Channel.Items, 1)
			assert.Equal(t, "issue5", rss.Channel.Items[0].Description)
			assert.NotEmpty(t, rss.Channel.Items[0].PubDate)
		})
	})

	t.Run("User", func(t *testing.T) {
		t.Run("Atom", func(t *testing.T) {
			req := NewRequest(t, "GET", "/user2.atom")
			resp := MakeRequest(t, req, http.StatusOK)

			data := resp.Body.String()
			assert.Contains(t, data, `<feed xmlns="http://www.w3.org/2005/Atom"`)
		})

		t.Run("RSS", func(t *testing.T) {
			req := NewRequest(t, "GET", "/user2.rss")
			resp := MakeRequest(t, req, http.StatusOK)

			data := resp.Body.String()
			assert.Contains(t, data, `<rss version="2.0"`)

			var rss RSS
			err := xml.Unmarshal(resp.Body.Bytes(), &rss)
			assert.NoError(t, err)
			assert.Contains(t, rss.Channel.Link, "/user2")
			assert.NotEmpty(t, rss.Channel.PubDate)
		})
	})

	t.Run("AuthorEmail", func(t *testing.T) {
		// user34 has public activity in user2/repo1, user2 published its releases
		user34 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 34})
		user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		user2.KeepEmailPrivate = false
		require.NoError(t, user_model.UpdateUserCols(t.Context(), user2, "keep_email_private"))

		for _, tc := range []struct {
			link   string
			author *user_model.User
		}{
			{"/" + user34.Name + ".atom", user34},
			{"/user2/repo1.atom", user34},
			{"/user2/repo1/releases.atom", user2},
		} {
			body := MakeRequest(t, NewRequest(t, "GET", tc.link), http.StatusOK).Body.String()
			assert.Contains(t, body, "<email>"+tc.author.GetPlaceholderEmail()+"</email>", tc.link)
			assert.NotContains(t, body, tc.author.Email, tc.link)

			body = MakeRequest(t, NewRequest(t, "GET", tc.link).AddBasicAuth("user4"), http.StatusOK).Body.String()
			assert.Contains(t, body, "<email>"+tc.author.Email+"</email>", tc.link)
		}
	})

	// TestFeedRepoContentTokenScopes ensures repository feed endpoints enforce the
	// repository token scope, so a PAT without repository scope cannot read private
	// repository commit/activity data through RSS/Atom feeds.
	t.Run("RepoContentTokenScopes", func(t *testing.T) {
		// user2/repo2 is a private repository owned by user2
		ownerReadToken := getUserToken(t, "user2", auth_model.AccessTokenScopeReadRepository)
		miscToken := getUserToken(t, "user2", auth_model.AccessTokenScopeReadMisc)

		urls := []string{
			"/user2/repo2.rss",
			"/user2/repo2.atom",
			"/user2/repo2/rss/branch/master",
			"/user2/repo2/atom/branch/master",
			"/user2/repo2/rss/branch/master/README.md",
			"/user2/repo2/tags.rss",
			"/user2/repo2/tags.atom",
			"/user2/repo2/releases.rss",
			"/user2/repo2/releases.atom",
		}

		for _, url := range urls {
			t.Run(url, func(t *testing.T) {
				// feed routes only accept basic auth, so authenticate as the advisory PoC does (user:token)
				reqDenied := NewRequest(t, "GET", url)
				reqDenied.SetBasicAuth("user2", miscToken)
				// a token without repository scope must be denied
				MakeRequest(t, reqDenied, http.StatusForbidden)

				reqAllowed := NewRequest(t, "GET", url)
				reqAllowed.SetBasicAuth("user2", ownerReadToken)
				// a token with repository read scope is allowed
				MakeRequest(t, reqAllowed, http.StatusOK)
			})
		}
	})

	t.Run("IssuesTokenScope", func(t *testing.T) {
		writeIssue := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteIssue)
		for index, body := range map[int]string{1: "comment on an issue", 2: "comment on a pull request"} {
			req := NewRequestWithJSON(t, "POST", fmt.Sprintf("/api/v1/repos/user2/repo1/issues/%d/comments", index), &api.CreateIssueCommentOption{Body: body})
			MakeRequest(t, req.AddTokenAuth(writeIssue), http.StatusCreated)
		}
		writeRepo := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteRepository)
		for event, body := range map[api.ReviewStateType]string{api.ReviewStateApproved: "comment of an approval", api.ReviewStateRequestChanges: "comment of a rejection"} {
			req := NewRequestWithJSON(t, "POST", "/api/v1/repos/user2/repo1/pulls/3/reviews", &api.CreatePullReviewOptions{Event: event, Body: body})
			review := DecodeJSON(t, MakeRequest(t, req.AddTokenAuth(writeRepo), http.StatusOK), &api.PullReview{})
			req = NewRequestWithJSON(t, "POST", fmt.Sprintf("/api/v1/repos/user2/repo1/pulls/3/reviews/%d/dismissals", review.ID), &api.DismissPullReviewOptions{Message: "reason of a dismissal"})
			MakeRequest(t, req.AddTokenAuth(writeRepo), http.StatusOK)
		}

		for _, tc := range []struct {
			name, password string
			visible        bool
		}{
			{"password", userPassword, true},
			{"all", getUserToken(t, "user2", auth_model.AccessTokenScopeAll), true},
			{"read:issue", getUserToken(t, "user2", auth_model.AccessTokenScopeReadUser, auth_model.AccessTokenScopeReadRepository, auth_model.AccessTokenScopeReadIssue), true},
			{"write:issue", getUserToken(t, "user2", auth_model.AccessTokenScopeReadUser, auth_model.AccessTokenScopeReadRepository, auth_model.AccessTokenScopeWriteIssue), true},
			{"read:repository", getUserToken(t, "user2", auth_model.AccessTokenScopeReadUser, auth_model.AccessTokenScopeReadRepository), false},
		} {
			for _, link := range []string{"/user2/repo1.rss", "/user2/repo1.atom", "/api/v1/repos/user2/repo1/activities/feeds", "/user2.rss", "/api/v1/users/user2/activities/feeds"} {
				resp := MakeRequest(t, NewRequest(t, "GET", link).AddBasicAuth("user2", tc.password), http.StatusOK)
				body := resp.Body.String()
				for _, content := range []string{"comment on a pull request", "comment on an issue", "comment of an approval", "comment of a rejection", "reason of a dismissal"} {
					assert.Equal(t, tc.visible, strings.Contains(body, content), "%s %s %s", tc.name, link, content)
				}
				if strings.HasPrefix(link, "/api/") {
					assert.Equal(t, strconv.Itoa(len(DecodeJSON(t, resp, []*api.Activity{}))), resp.Header().Get("X-Total-Count"), tc.name)
				}
			}
		}
	})

	t.Run("Links", func(t *testing.T) {
		require.NoError(t, db.Insert(t.Context(), []*activities_model.Action{
			{UserID: 2, ActUserID: 2, RepoID: 1, OpType: activities_model.ActionPublishRelease, RefName: "refs/tags/v#1%20", Content: "1"},
			{UserID: 2, ActUserID: 2, RepoID: 1, OpType: activities_model.ActionMirrorSyncCreate, RefName: "refs/tags/v1.1"},
			{UserID: 2, ActUserID: 2, RepoID: 1, OpType: activities_model.ActionCommitRepo, RefName: "refs/heads/master", Content: `{"Len":2,"CompareURL":"user2/repo1/compare/a...b"}`},
			{UserID: 2, ActUserID: 2, RepoID: 1, OpType: activities_model.ActionCommitRepo, RefName: "refs/heads/develop", Content: `{"Len":2}`},
		}))
		for link, expectedPaths := range map[string][]string{
			"/user2/repo1.rss":                         {"/releases/tag/v%231%2520", "/src/tag/v1.1", "/compare/a...b", "/src/branch/develop"},
			"/user2/repo1/releases.rss":                {"/releases"},
			"/user2/repo1/rss/branch/master":           {"/src/branch/master"},
			"/user2/repo1/rss/branch/master/README.md": {"/src/branch/master/README.md"},
		} {
			body := MakeRequest(t, NewRequest(t, "GET", link), http.StatusOK).Body.String()
			for _, path := range expectedPaths {
				assert.Contains(t, body, "<link>"+setting.AppURL+"user2/repo1"+path+"</link>")
			}
		}
		assert.Contains(t, MakeRequest(t, NewRequest(t, "GET", "/user2?tab=activity"), http.StatusOK).Body.String(), `"/user2/repo1/releases/tag/v%231%2520"`)
	})

	t.Run("RepoTagsWithoutReleasesAccess", func(t *testing.T) {
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		require.NoError(t, repo_service.UpdateRepositoryUnits(t.Context(), repo, nil, []unit_model.Type{unit_model.TypeReleases}))

		resp := MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/tags.rss"), http.StatusOK)
		data := resp.Body.String()
		assert.Contains(t, data, "/user2/repo1/src/tag/v1.0")
		assert.NotContains(t, data, "pre-release")
		assert.NotContains(t, data, "some text for a pre release")
	})

	t.Run("RepoBranchFeedWithoutCodeAccess", func(t *testing.T) {
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		require.NoError(t, repo_service.UpdateRepositoryUnits(t.Context(), repo, nil, []unit_model.Type{unit_model.TypeCode}))
		MakeRequest(t, NewRequest(t, "GET", "/user2/repo1").SetHeader("Accept", "application/rss+xml"), http.StatusNotFound)
		MakeRequest(t, NewRequest(t, "GET", "/user2/repo1").SetHeader("Accept", "application/atom+xml"), http.StatusNotFound)
		MakeRequest(t, NewRequest(t, "GET", "/user2/repo1.rss"), http.StatusOK)
	})
}

// TestProfileActivityCollaborator ensures that a collaborator with access to a private
// repository can see activities for that repository on the target user's profile activity tab,
// while users without access cannot see them.
func TestProfileActivityCollaborator(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	// user16 owns private repo22 (big_test_private_3)
	// user15 is a collaborator on repo22, user4 is not
	const privateRepoMarker = "user16/big_test_private_3"

	// Collaborator user15 viewing user16's activity tab should see privateRepoMarker
	sessionUser15 := loginUser(t, "user15")
	reqCollab := NewRequest(t, "GET", "/user16?tab=activity")
	respCollab := sessionUser15.MakeRequest(t, reqCollab, http.StatusOK)
	assert.Contains(t, respCollab.Body.String(), privateRepoMarker)

	// Non-collaborator user4 viewing user16's activity tab must NOT see privateRepoMarker
	sessionUser4 := loginUser(t, "user4")
	reqNonCollab := NewRequest(t, "GET", "/user16?tab=activity")
	respNonCollab := sessionUser4.MakeRequest(t, reqNonCollab, http.StatusOK)
	assert.NotContains(t, respNonCollab.Body.String(), privateRepoMarker)

	// Anonymous viewer must NOT see privateRepoMarker
	reqAnon := NewRequest(t, "GET", "/user16?tab=activity")
	respAnon := MakeRequest(t, reqAnon, http.StatusOK)
	assert.NotContains(t, respAnon.Body.String(), privateRepoMarker)

	// Collaborator user15 using a public-only token must NOT see privateRepoMarker
	publicOnlyToken := getUserToken(t, "user15", auth_model.AccessTokenScopeReadUser, auth_model.AccessTokenScopePublicOnly)
	reqPublicOnly := NewRequest(t, "GET", "/user16?tab=activity")
	reqPublicOnly.SetBasicAuth("user15", publicOnlyToken)
	respPublicOnly := MakeRequest(t, reqPublicOnly, http.StatusOK)
	assert.NotContains(t, respPublicOnly.Body.String(), privateRepoMarker)
}
