// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/organization"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	repo_service "gitea.dev/services/repository"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func enableRepoDependencies(t *testing.T, repoID int64) {
	t.Helper()

	repoUnit := unittest.AssertExistsAndLoadBean(t, &repo_model.RepoUnit{RepoID: repoID, Type: unit.TypeIssues})
	repoUnit.IssuesConfig().EnableDependencies = true
	assert.NoError(t, repo_model.UpdateRepoUnitConfig(t.Context(), repoUnit))
}

func TestAPICreateIssueDependencyCrossRepoPermission(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	for _, method := range []string{"POST", "DELETE"} {
		t.Run(method, func(t *testing.T) {
			if method == "DELETE" {
				assert.NoError(t, unittest.LoadFixtures())
			}

			targetRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
			targetIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: targetRepo.ID, Index: 1})
			dependencyRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
			assert.True(t, dependencyRepo.IsPrivate)
			dependencyIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: dependencyRepo.ID, Index: 2})

			enableRepoDependencies(t, targetIssue.RepoID)
			enableRepoDependencies(t, dependencyRepo.ID)

			if method == "DELETE" {
				user1 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
				assert.NoError(t, issues_model.CreateIssueDependency(t.Context(), user1, targetIssue, dependencyIssue))
			}

			// remove user 40 access from target repository
			_, err := db.DeleteByID[access_model.Access](t.Context(), 30)
			assert.NoError(t, err)

			url := fmt.Sprintf("/api/v1/repos/%s/%s/issues/%d/dependencies", "user2", "repo1", targetIssue.Index)
			dependencyMeta := &api.IssueMeta{
				Owner: "user2",
				Name:  "repo2",
				Index: dependencyIssue.Index,
			}

			user40 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 40})
			// user40 has no access to both target issue and dependency issue
			writerToken := getUserToken(t, "user40", auth_model.AccessTokenScopeWriteIssue)
			checkDependency := func(expectedStatus int, exists bool) {
				req := NewRequestWithJSON(t, method, url, dependencyMeta).
					AddTokenAuth(writerToken)
				MakeRequest(t, req, expectedStatus)
				if exists {
					unittest.AssertExistsAndLoadBean(t, &issues_model.IssueDependency{
						IssueID:      targetIssue.ID,
						DependencyID: dependencyIssue.ID,
					})
				} else {
					unittest.AssertNotExistsBean(t, &issues_model.IssueDependency{
						IssueID:      targetIssue.ID,
						DependencyID: dependencyIssue.ID,
					})
				}
			}
			checkDependency(http.StatusNotFound, method == "DELETE")

			// a hidden issue is answered like a missing issue or repository
			notFoundBody := func(url string, meta *api.IssueMeta) string {
				req := NewRequestWithJSON(t, method, url, meta).AddTokenAuth(writerToken)
				return MakeRequest(t, req, http.StatusNotFound).Body.String()
			}
			hiddenBody := notFoundBody(url, dependencyMeta)
			assert.Equal(t, hiddenBody, notFoundBody(url, &api.IssueMeta{Owner: "user2", Name: "repo2", Index: 999}))
			assert.Equal(t, hiddenBody, notFoundBody(url, &api.IssueMeta{Owner: "user2", Name: "no-such-repo", Index: 1}))
			assert.Equal(t, hiddenBody, notFoundBody("/api/v1/repos/user2/repo1/issues/999/dependencies", dependencyMeta))

			// add user40 as a collaborator to dependency repository with read permission
			assert.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), dependencyRepo, user40, perm.AccessModeRead))

			// try again after getting read permission to dependency repository
			checkDependency(http.StatusNotFound, method == "DELETE")

			// add user40 as a collaborator to target repository with write permission
			assert.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), targetRepo, user40, perm.AccessModeWrite))

			checkDependency(http.StatusCreated, method == "POST")
		})
	}

	t.Run("CreateCrossOwner", func(t *testing.T) {
		session := loginUser(t, "user2")
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteIssue)
		req := NewRequestWithJSON(t, "POST", "/api/v1/repos/user2/repo1/issues/1/dependencies", &api.IssueMeta{Owner: "org3", Name: "repo3", Index: 1})
		MakeRequest(t, req.AddTokenAuth(token), http.StatusBadRequest)

		req = NewRequestWithValues(t, "POST", "/user2/repo1/issues/1/dependency/add", map[string]string{"newDependency": "6"})
		resp := session.MakeRequest(t, req, http.StatusBadRequest)
		assert.Equal(t, "Both issues must be in repositories of the same owner.", test.ParseJSONError(resp.Body.Bytes()).ErrorMessage)
	})

	t.Run("WebDelete", func(t *testing.T) {
		assert.NoError(t, unittest.LoadFixtures())

		targetRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		targetIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: targetRepo.ID, Index: 1})
		dependencyRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
		assert.True(t, dependencyRepo.IsPrivate)
		dependencyIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: dependencyRepo.ID, Index: 1})

		enableRepoDependencies(t, targetIssue.RepoID)
		enableRepoDependencies(t, dependencyRepo.ID)

		user1 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
		assert.NoError(t, issues_model.CreateIssueDependency(t.Context(), user1, targetIssue, dependencyIssue))

		user40 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 40})
		assert.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), targetRepo, user40, perm.AccessModeWrite))

		session := loginUser(t, user40.Name)
		req := NewRequestWithValues(t, "POST", fmt.Sprintf("/user2/repo1/issues/%d/dependency/delete", targetIssue.Index), map[string]string{
			"removeDependencyID": strconv.FormatInt(dependencyIssue.ID, 10),
			"dependencyType":     "blockedBy",
		})
		session.MakeRequest(t, req, http.StatusNotFound)
		unittest.AssertExistsAndLoadBean(t, &issues_model.IssueDependency{IssueID: targetIssue.ID, DependencyID: dependencyIssue.ID})

		assert.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), dependencyRepo, user40, perm.AccessModeRead))

		req = NewRequestWithValues(t, "POST", fmt.Sprintf("/user2/repo1/issues/%d/dependency/delete", targetIssue.Index), map[string]string{
			"removeDependencyID": strconv.FormatInt(dependencyIssue.ID, 10),
			"dependencyType":     "blockedBy",
		})
		session.MakeRequest(t, req, http.StatusOK)
		unittest.AssertNotExistsBean(t, &issues_model.IssueDependency{IssueID: targetIssue.ID, DependencyID: dependencyIssue.ID})
	})
}

func TestWebIssueDependencyNeedsRead(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	_, err := db.Exec(t.Context(), "UPDATE team SET authorize = ? WHERE id = ?", perm.AccessModeNone, 2)
	require.NoError(t, err)
	_, err = db.DeleteByBean(t.Context(), &organization.TeamUnit{TeamID: 2, Type: unit.TypeIssues})
	require.NoError(t, err)
	enableRepoDependencies(t, 3)
	hiddenIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: 3, Index: 1})
	pull := &issues_model.Issue{RepoID: 3, Index: 100, PosterID: 4, Title: "pull", IsPull: true}
	require.NoError(t, db.Insert(t.Context(), pull))
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	session := loginUser(t, "user4")

	assertSameAsMissing := func(t *testing.T, action, field string, status int) {
		t.Helper()
		var messages []string
		for _, id := range []string{strconv.FormatInt(hiddenIssue.ID, 10), "99999"} {
			req := NewRequestWithValues(t, "POST", "/org3/repo3/issues/100/dependency/"+action, map[string]string{field: id, "dependencyType": "blockedBy"})
			body := session.MakeRequest(t, req, status).Body
			message := body.String()
			if status == http.StatusBadRequest {
				message = test.ParseJSONError(body.Bytes()).ErrorMessage
			}
			messages = append(messages, strings.ReplaceAll(message, id, "ID"))
		}
		assert.NotEmpty(t, messages[0])
		assert.Equal(t, messages[1], messages[0])
	}
	assertSameAsMissing(t, "add", "newDependency", http.StatusBadRequest)
	unittest.AssertNotExistsBean(t, &issues_model.IssueDependency{IssueID: pull.ID, DependencyID: hiddenIssue.ID})

	require.NoError(t, issues_model.CreateIssueDependency(t.Context(), owner, pull, hiddenIssue))
	assertSameAsMissing(t, "delete", "removeDependencyID", http.StatusNotFound)
	unittest.AssertExistsAndLoadBean(t, &issues_model.IssueDependency{IssueID: pull.ID, DependencyID: hiddenIssue.ID})
}

func TestIssueDependencyCrossRepoVisibility(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	targetIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: 1, Index: 1})
	dependencyRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	assert.True(t, dependencyRepo.IsPrivate)
	dependencyIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: dependencyRepo.ID, Index: 1})
	enableRepoDependencies(t, targetIssue.RepoID)
	enableRepoDependencies(t, dependencyRepo.ID)
	user1 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	assert.NoError(t, issues_model.CreateIssueDependency(t.Context(), user1, dependencyIssue, targetIssue))

	session := loginUser(t, "user40")
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeReadIssue)
	assertDependencyVisible := func(visible bool) {
		t.Helper()
		req := NewRequest(t, "GET", "/api/v1/repos/user2/repo1/issues/1/timeline").AddTokenAuth(token)
		resp := MakeRequest(t, req, http.StatusOK)
		comments := DecodeJSON(t, resp, []*api.TimelineComment{})
		assert.Equal(t, visible, slices.ContainsFunc(comments, func(c *api.TimelineComment) bool { return c.Type == "add_dependency" }))
		assert.Equal(t, strconv.Itoa(len(comments)), resp.Header().Get("X-Total-Count"))

		req = NewRequest(t, "GET", "/api/v1/repos/user2/repo1/issues/1/blocks").AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusOK)
		blocked := DecodeJSON(t, resp, []*api.Issue{})
		assert.Equal(t, visible, len(blocked) == 1)
		assert.Equal(t, strconv.Itoa(len(blocked)), resp.Header().Get("X-Total-Count"))

		resp = session.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/issues/1"), http.StatusOK)
		assert.Equal(t, visible, NewHTMLParser(t, resp.Body).Find(`.timeline-item a[href$="/org3/repo3/issues/1"]`).Length() > 0)
	}

	assertDependencyVisible(false)

	blockedIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: 1, Index: 4})
	assert.NoError(t, issues_model.CreateIssueDependency(t.Context(), user1, blockedIssue, dependencyIssue))
	writer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
	targetRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: targetIssue.RepoID})
	assert.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), targetRepo, writer, perm.AccessModeWrite))
	writerSession := loginUser(t, writer.Name)
	writerToken := getTokenForLoggedInUser(t, writerSession, auth_model.AccessTokenScopeReadIssue)
	resp := MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user2/repo1/issues/4/dependencies").AddTokenAuth(writerToken), http.StatusOK)
	dependencies := DecodeJSON(t, resp, []*api.Issue{})
	if assert.Len(t, dependencies, 1) {
		assert.Equal(t, "HIDDEN", dependencies[0].Title)
		assert.Zero(t, dependencies[0].Index)
		assert.Nil(t, dependencies[0].Repo)
	}
	resp = writerSession.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/issues/4"), http.StatusOK)
	assert.NotContains(t, resp.Body.String(), dependencyRepo.FullName())
	user40 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 40})
	assert.NoError(t, repo_service.AddOrUpdateCollaborator(t.Context(), dependencyRepo, user40, perm.AccessModeRead))
	assertDependencyVisible(true)
}

func TestIssueCandidates(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	enableRepoDependencies(t, 1)
	assert.NoError(t, db.Insert(t.Context(), []*issues_model.IssueDependency{
		{UserID: 2, IssueID: 1, DependencyID: 2},
		{UserID: 2, IssueID: 3, DependencyID: 1},
		{UserID: 2, IssueID: 11, DependencyID: 2},
	}))

	session := loginUser(t, "user2")
	candidates := func(link string) []int64 {
		return decodeIssueIDs(t, session.MakeRequest(t, NewRequest(t, "GET", link), http.StatusOK))
	}

	assert.Equal(t, []int64{11, 19, 10, 7}, candidates("/user2/repo1/issues/1/dependency/candidates"))
	loginUser(t, "user4").MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/issues/1/dependency/candidates"), http.StatusNotFound)

	assert.Equal(t, []int64{5, 17, 16, 15, 14, 13, 6, 10, 7, 4}, candidates("/user2/repo1/issues/1/duplicate/candidates"))
	assert.Equal(t, []int64{17, 7}, candidates("/user2/repo1/issues/1/duplicate/candidates?q=%232"))

	defer test.MockVariableValue(&setting.Service.AllowCrossRepositoryDependencies, false)()
	defer test.MockVariableValue(&setting.UI.IssuePagingNum, 1)()
	assert.Equal(t, []int64{3}, candidates("/user2/repo1/pulls/2/dependency/candidates"))
	assert.Equal(t, []int64{1}, candidates("/user2/repo1/pulls/5/dependency/candidates?q=1"))
}
