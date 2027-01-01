// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	unit_model "gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	webhook_model "gitea.dev/models/webhook"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	webhook_module "gitea.dev/modules/webhook"
	"gitea.dev/services/convert"
	"gitea.dev/services/forms"
	"gitea.dev/services/gitdiff"
	issue_service "gitea.dev/services/issue"
	pull_service "gitea.dev/services/pull"
	repo_service "gitea.dev/services/repository"
	files_service "gitea.dev/services/repository/files"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIViewPulls(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})

	ctx := NewAPITestContext(t, "user2", repo.Name, auth_model.AccessTokenScopeReadRepository)

	req := NewRequestf(t, "GET", "/api/v1/repos/%s/%s/pulls?state=all", owner.Name, repo.Name).
		AddTokenAuth(ctx.Token)
	resp := ctx.Session.MakeRequest(t, req, http.StatusOK)

	pulls := DecodeJSON(t, resp, []*api.PullRequest{})
	expectedLen := unittest.GetCount(t, &issues_model.Issue{RepoID: repo.ID}, unittest.Cond("is_pull = ?", true))
	assert.Len(t, pulls, expectedLen)

	assert.Len(t, pulls, 3)
	pull := pulls[0]
	assert.EqualValues(t, 1, pull.Poster.ID)
	assert.Len(t, pull.RequestedReviewers, 2)
	assert.Empty(t, pull.RequestedReviewersTeams)
	assert.EqualValues(t, 5, pull.RequestedReviewers[0].ID)
	assert.EqualValues(t, 6, pull.RequestedReviewers[1].ID)

	if assert.EqualValues(t, 5, pull.ID) {
		resp = ctx.Session.MakeRequest(t, NewRequest(t, "GET", pull.DiffURL), http.StatusOK)
		bs, err := io.ReadAll(resp.Body)
		assert.NoError(t, err)
		patch, err := gitdiff.ParsePatch(t.Context(), 1000, 5000, 10, bytes.NewReader(bs))
		assert.NoError(t, err)
		if assert.Len(t, patch.Files, 1) {
			assert.Equal(t, "File-WoW", patch.Files[0].Name)
			// FIXME: The old name should be empty if it's a file add type
			assert.Equal(t, "File-WoW", patch.Files[0].OldName)
			assert.Equal(t, 1, patch.Files[0].Addition)
			assert.Equal(t, 0, patch.Files[0].Deletion)
			assert.Equal(t, gitdiff.DiffFileAdd, patch.Files[0].Type)
		}

		t.Run(fmt.Sprintf("APIGetPullFiles_%d", pull.ID),
			doAPIGetPullFiles(ctx, pull, func(t *testing.T, files []*api.ChangedFile) {
				if assert.Len(t, files, 1) {
					assert.Equal(t, "File-WoW", files[0].Filename)
					assert.Empty(t, files[0].PreviousFilename)
					assert.Equal(t, 1, files[0].Additions)
					assert.Equal(t, 1, files[0].Changes)
					assert.Equal(t, 0, files[0].Deletions)
					assert.Equal(t, "added", files[0].Status)
				}
			}))
	}

	pull = pulls[1]
	assert.EqualValues(t, 1, pull.Poster.ID)
	assert.Len(t, pull.RequestedReviewers, 4)
	assert.Empty(t, pull.RequestedReviewersTeams)
	assert.EqualValues(t, 3, pull.RequestedReviewers[0].ID)
	assert.EqualValues(t, 4, pull.RequestedReviewers[1].ID)
	assert.EqualValues(t, 2, pull.RequestedReviewers[2].ID)
	assert.EqualValues(t, 5, pull.RequestedReviewers[3].ID)

	if assert.EqualValues(t, 2, pull.ID) {
		resp = ctx.Session.MakeRequest(t, NewRequest(t, "GET", pull.DiffURL), http.StatusOK)
		bs, err := io.ReadAll(resp.Body)
		assert.NoError(t, err)
		patch, err := gitdiff.ParsePatch(t.Context(), 1000, 5000, 10, bytes.NewReader(bs))
		assert.NoError(t, err)
		if assert.Len(t, patch.Files, 1) {
			assert.Equal(t, "README.md", patch.Files[0].Name)
			assert.Equal(t, "README.md", patch.Files[0].OldName)
			assert.Equal(t, 4, patch.Files[0].Addition)
			assert.Equal(t, 1, patch.Files[0].Deletion)
			assert.Equal(t, gitdiff.DiffFileChange, patch.Files[0].Type)
		}

		t.Run(fmt.Sprintf("APIGetPullFiles_%d", pull.ID),
			doAPIGetPullFiles(ctx, pull, func(t *testing.T, files []*api.ChangedFile) {
				if assert.Len(t, files, 1) {
					assert.Equal(t, "README.md", files[0].Filename)
					// FIXME: The PreviousFilename name should be the same as Filename if it's a file change
					assert.Empty(t, files[0].PreviousFilename)
					assert.Equal(t, 4, files[0].Additions)
					assert.Equal(t, 1, files[0].Deletions)
					assert.Equal(t, "changed", files[0].Status)
				}
			}))
	}

	pull = pulls[2]
	assert.True(t, pull.HasMerged)
	if assert.NotNil(t, pull.MergedBy) {
		assert.EqualValues(t, 2, pull.MergedBy.ID)
	}

	pull = pulls[0]
	assert.EqualValues(t, 1, pull.Poster.ID)
	assert.Len(t, pull.RequestedReviewers, 2)
	assert.Empty(t, pull.RequestedReviewersTeams)
	assert.EqualValues(t, 5, pull.RequestedReviewers[0].ID)

	if assert.EqualValues(t, 5, pull.ID) {
		resp = ctx.Session.MakeRequest(t, NewRequest(t, "GET", pull.DiffURL), http.StatusOK)
		bs, err := io.ReadAll(resp.Body)
		assert.NoError(t, err)
		patch, err := gitdiff.ParsePatch(t.Context(), 1000, 5000, 10, bytes.NewReader(bs))
		assert.NoError(t, err)
		assert.Len(t, patch.Files, 1)

		t.Run(fmt.Sprintf("APIGetPullFiles_%d", pull.ID),
			doAPIGetPullFiles(ctx, pull, func(t *testing.T, files []*api.ChangedFile) {
				assert.Len(t, files, 1)
			}))
	}

	t.Run("APIGetPullFilesPagination", func(t *testing.T) {
		req := NewRequest(t, "GET", "/api/v1/repos/user2/commitsonpr/pulls/1/files?limit=2&page=2&skip-to=test10.txt")
		resp := MakeRequest(t, req, http.StatusOK)
		assert.Equal(t, "true", resp.Header().Get("X-HasMore"))
		files := DecodeJSON(t, resp, []*api.ChangedFile{})
		require.Len(t, files, 2)
		assert.Equal(t, "test3.txt", files[0].Filename)
		assert.Equal(t, "test4.txt", files[1].Filename)
	})

	t.Run("ListFilters", func(t *testing.T) {
		writeToken := getTokenForLoggedInUser(t, ctx.Session, auth_model.AccessTokenScopeWriteRepository)
		req := NewRequestWithJSON(t, http.MethodPatch, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/3", owner.Name, repo.Name), &api.EditPullRequestOption{
			State: new(string(api.StateClosed)),
		}).AddTokenAuth(writeToken)
		MakeRequest(t, req, http.StatusCreated)

		for query, want := range map[string][]int64{
			"":                                            {2, 5},
			"state=closed":                                {3},
			"state=all":                                   {2, 3, 5},
			"state=all&labels=1&labels=2&labels=4":        {2},
			"state=all&base_branch=branch2":               {5},
			"state=all&base=branch2":                      {5},
			"state=all&head=branch2":                      {3},
			"state=all&head=user2:branch2":                {3},
			"state=all&head=user2/repo1:branch2":          {3},
			"state=all&head=master...branch2":             {},
			"state=all&head=:branch2":                     {},
			"state=all&head=user5:branch2":                {},
			"state=all&head=user2/repo-not-exist:branch2": {},
		} {
			req := NewRequestf(t, "GET", "/api/v1/repos/%s/%s/pulls?%s", owner.Name, repo.Name, query).AddTokenAuth(ctx.Token)
			resp := ctx.Session.MakeRequest(t, req, http.StatusOK)
			assert.Equal(t, strconv.Itoa(len(want)), resp.Header().Get("X-Total-Count"), query)
			listed := DecodeJSON(t, resp, []*api.PullRequest{})
			indexes := make([]int64, 0, len(listed))
			for _, pr := range listed {
				indexes = append(indexes, pr.Index)
			}
			assert.ElementsMatch(t, want, indexes, query)
		}
	})

	t.Run("RequestedReviewersTeams", func(t *testing.T) {
		writeToken := getTokenForLoggedInUser(t, ctx.Session, auth_model.AccessTokenScopeWriteRepository)
		req := NewRequestWithJSON(t, http.MethodPost, "/api/v1/repos/org3/repo3/pulls/2/requested_reviewers", &api.PullReviewRequestOptions{
			TeamReviewers: []string{"team1"},
		}).AddTokenAuth(writeToken)
		MakeRequest(t, req, http.StatusCreated)

		req = NewRequest(t, "GET", "/api/v1/repos/org3/repo3/pulls").AddTokenAuth(ctx.Token)
		listed := DecodeJSON(t, ctx.Session.MakeRequest(t, req, http.StatusOK), []*api.PullRequest{})
		require.Len(t, listed, 1)
		require.Len(t, listed[0].RequestedReviewersTeams, 1)
		assert.Equal(t, "team1", listed[0].RequestedReviewersTeams[0].Name)
		assert.Equal(t, "org3", listed[0].RequestedReviewersTeams[0].Organization.UserName)
	})

	t.Run("APIViewPullsByBaseHead", func(t *testing.T) {
		req := NewRequestf(t, "GET", "/api/v1/repos/%s/%s/pulls/master/branch2", owner.Name, repo.Name).
			AddTokenAuth(ctx.Token)
		resp := ctx.Session.MakeRequest(t, req, http.StatusOK)

		pull := DecodeJSON(t, resp, &api.PullRequest{})
		assert.EqualValues(t, 3, pull.Index)
		assert.EqualValues(t, 2, pull.ID)

		req = NewRequestf(t, "GET", "/api/v1/repos/%s/%s/pulls/master/branch-not-exist", owner.Name, repo.Name).
			AddTokenAuth(ctx.Token)
		ctx.Session.MakeRequest(t, req, http.StatusNotFound)
	})

	t.Run("APICommitPullRequest", func(t *testing.T) {
		mergedCommitSHA := "1a8823cd1a9549fde083f992f6b9b87a7ab74fb3"
		req := NewRequestf(t, "GET", "/api/v1/repos/%s/%s/commits/%s/pull", owner.Name, repo.Name, mergedCommitSHA).AddTokenAuth(ctx.Token)
		ctx.Session.MakeRequest(t, req, http.StatusOK)
		require.NoError(t, repo_model.SetArchiveRepoState(t.Context(), repo, true))
		ctx.Session.MakeRequest(t, req, http.StatusOK)
		require.NoError(t, repo_model.SetArchiveRepoState(t.Context(), repo, false))

		invalidCommitSHA := "abcd1234abcd1234abcd1234abcd1234abcd1234"
		req = NewRequestf(t, "GET", "/api/v1/repos/%s/%s/commits/%s/pull", owner.Name, repo.Name, invalidCommitSHA).AddTokenAuth(ctx.Token)
		ctx.Session.MakeRequest(t, req, http.StatusNotFound)

		pullsUnit := unittest.AssertExistsAndLoadBean(t, &repo_model.RepoUnit{RepoID: repo.ID, Type: unit_model.TypePullRequests})
		require.NoError(t, db.DeleteByIDs[repo_model.RepoUnit](t.Context(), pullsUnit.ID))
		defer unittest.InsertBeansWithExplicitIDs(t, "repo_unit", pullsUnit)
		req = NewRequestf(t, "GET", "/api/v1/repos/%s/%s/commits/%s/pull", owner.Name, repo.Name, mergedCommitSHA).AddTokenAuth(ctx.Token)
		ctx.Session.MakeRequest(t, req, http.StatusNotFound)
	})

	t.Run("HeadRepoHiddenWhenInaccessible", func(t *testing.T) {
		session := loginUser(t, "user31")
		forkToken := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
		MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/repos/user2/repo1/forks", &api.CreateForkOption{}).AddTokenAuth(forkToken), http.StatusAccepted)
		visible := DecodeJSON(t, MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/repos/user2/repo1/pulls", &api.CreatePullRequestOption{
			Head: "user31:branch2", Base: "master", Title: "pull from a private user's fork",
		}).AddTokenAuth(forkToken), http.StatusCreated), &api.PullRequest{})
		require.NotNil(t, visible.Head.Repository)
		require.NotEmpty(t, visible.Head.Sha)

		prURL := fmt.Sprintf("/api/v1/repos/user2/repo1/pulls/%d", visible.Index)
		var listed []*api.PullRequest
		DecodeJSON(t, MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user2/repo1/pulls?poster=user31"), http.StatusOK), &listed)
		require.Len(t, listed, 1)

		fork := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: visible.Head.RepoID})
		require.NoError(t, repo_service.ConvertForkToNormalRepository(t.Context(), fork))
		byHead := DecodeJSON(t, MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user2/repo1/pulls?head=user31:branch2"), http.StatusOK), []*api.PullRequest{})
		assert.Empty(t, byHead)
		byHead = DecodeJSON(t, MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user2/repo1/pulls?head=user31:branch2").AddTokenAuth(forkToken), http.StatusOK), []*api.PullRequest{})
		require.Len(t, byHead, 1)
		assert.Equal(t, visible.Index, byHead[0].Index)
		for _, hidden := range []*api.PullRequest{
			DecodeJSON(t, MakeRequest(t, NewRequest(t, "GET", prURL), http.StatusOK), &api.PullRequest{}),
			listed[0],
		} {
			assert.Nil(t, hidden.Head.Repository)
			assert.EqualValues(t, -1, hidden.Head.RepoID)
			assert.Equal(t, visible.Head.Name, hidden.Head.Name)
			assert.Equal(t, visible.Head.Sha, hidden.Head.Sha)
		}

		pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{BaseRepoID: 1, Index: visible.Index})
		assert.NotNil(t, convert.ToPayloadPullRequest(t.Context(), pr, nil).Head.Repository)
	})
}

// TestAPIMergePullWIP ensures that we can't merge a WIP pull request
func TestAPIMergePullWIP(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{Status: issues_model.PullRequestStatusMergeable}, unittest.Cond("has_merged = ?", false))
	pr.LoadIssue(t.Context())
	issue_service.ChangeTitle(t.Context(), pr.Issue, owner, setting.Repository.PullRequest.WorkInProgressPrefixes[0]+" "+pr.Issue.Title)

	// force reload
	pr.LoadAttributes(t.Context())

	assert.Contains(t, pr.Issue.Title, setting.Repository.PullRequest.WorkInProgressPrefixes[0])

	session := loginUser(t, owner.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
	req := NewRequestWithJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d/merge", owner.Name, repo.Name, pr.Index), &forms.MergePullRequestForm{
		MergeMessageField: pr.Issue.Title,
		Do:                string(repo_model.MergeStyleMerge),
	}).AddTokenAuth(token)

	MakeRequest(t, req, http.StatusMethodNotAllowed)
}

func TestAPIMergePull(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, giteaURL *url.URL) {
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
		apiCtx := NewAPITestContext(t, repo.OwnerName, repo.Name, auth_model.AccessTokenScopeWriteRepository)

		checkBranchExists := func(t *testing.T, branchName string, status int) {
			req := NewRequest(t, "GET", fmt.Sprintf("/api/v1/repos/%s/%s/branches/%s", owner.Name, repo.Name, branchName)).AddTokenAuth(apiCtx.Token)
			MakeRequest(t, req, status)
		}

		createTestBranchPR := func(t *testing.T, branchName string) *api.PullRequest {
			testCreateFileInBranch(t, owner, repo, createFileInBranchOptions{NewBranch: branchName}, map[string]string{"a-new-file-" + branchName + ".txt": "dummy content"})
			prDTO, err := doAPICreatePullRequest(apiCtx, repo.OwnerName, repo.Name, repo.DefaultBranch, branchName)(t)
			require.NoError(t, err)
			return &prDTO
		}

		performMerge := func(t *testing.T, prIndex int64, params map[string]any, optExpectedStatus ...int) *httptest.ResponseRecorder {
			req := NewRequestWithJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d/merge", owner.Name, repo.Name, prIndex), params).AddTokenAuth(apiCtx.Token)
			expectedStatus := util.OptionalArg(optExpectedStatus, http.StatusOK)
			return MakeRequest(t, req, expectedStatus)
		}

		t.Run("Normal", func(t *testing.T) {
			newBranch := "test-pull-1"
			prDTO := createTestBranchPR(t, newBranch)
			issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{RepoID: repo.ID, Index: prDTO.Index})
			_, err := issues_model.CreateIssueStopwatch(t.Context(), owner, issue)
			require.NoError(t, err)
			performMerge(t, prDTO.Index, map[string]any{"do": "merge", "delete_branch_after_merge": false})
			unittest.AssertNotExistsBean(t, &issues_model.Stopwatch{IssueID: issue.ID, UserID: owner.ID})
			unittest.AssertExistsAndLoadBean(t, &issues_model.TrackedTime{IssueID: issue.ID, UserID: owner.ID})
			checkBranchExists(t, newBranch, http.StatusOK)
			// try to merge again, make sure we cannot perform a merge on the same PR
			performMerge(t, prDTO.Index, map[string]any{"do": "merge"}, http.StatusMethodNotAllowed)
		})

		t.Run("DeleteBranchAfterMergeByDefault", func(t *testing.T) {
			newBranch := "test-pull-2"
			prDTO := createTestBranchPR(t, newBranch)
			performMerge(t, prDTO.Index, map[string]any{"do": "merge"})
			checkBranchExists(t, newBranch, http.StatusNotFound)
		})

		t.Run("DeleteBranchAfterMergeDisabledByRepoSettings", func(t *testing.T) {
			prUnit, err := repo.GetUnit(t.Context(), unit_model.TypePullRequests)
			require.NoError(t, err)
			prUnit.PullRequestsConfig().DefaultDeleteBranchAfterMerge = false
			require.NoError(t, repo_service.UpdateRepositoryUnits(t.Context(), repo, []repo_model.RepoUnit{{
				RepoID: repo.ID,
				Type:   unit_model.TypePullRequests,
				Config: prUnit.PullRequestsConfig(),
			}}, nil))

			keptPR := createTestBranchPR(t, "test-pull-3")
			performMerge(t, keptPR.Index, map[string]any{"do": "merge"})
			checkBranchExists(t, "test-pull-3", http.StatusOK)

			deletedPR := createTestBranchPR(t, "test-pull-4")
			performMerge(t, deletedPR.Index, map[string]any{"do": "merge", "delete_branch_after_merge": true})
			checkBranchExists(t, "test-pull-4", http.StatusNotFound)
		})

		t.Run("SquashMergePreservesFormMessage", func(t *testing.T) {
			req := NewRequestWithValues(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d/merge", owner.Name, repo.Name, createTestBranchPR(t, "squash-form-message").Index), map[string]string{
				"do":                  "squash",
				"merge_message_field": "custom squash message",
			}).AddTokenAuth(apiCtx.Token)
			MakeRequest(t, req, http.StatusOK)

			req = NewRequestf(t, http.MethodGet, "/api/v1/repos/%s/%s/git/commits/%s", owner.Name, repo.Name, repo.DefaultBranch).AddTokenAuth(apiCtx.Token)
			assert.Contains(t, DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.Commit{}).RepoCommit.Message, "\n\ncustom squash message")
		})

		t.Run("MergeStyleValidationAndDefault", func(t *testing.T) {
			prUnit := unittest.AssertExistsAndLoadBean(t, &repo_model.RepoUnit{RepoID: repo.ID, Type: unit_model.TypePullRequests})
			prUnit.PullRequestsConfig().AllowMerge = false
			prUnit.PullRequestsConfig().DefaultMergeStyle = repo_model.MergeStyleSquash
			require.NoError(t, repo_model.UpdateRepoUnitConfig(t.Context(), prUnit))

			resp := performMerge(t, createTestBranchPR(t, "test-pull-invalid-style").Index, map[string]any{"do": "merge", "merge_when_checks_succeed": true}, http.StatusBadRequest)
			assert.Equal(t, "You cannot use this merge option for this pull request.", DecodeJSON(t, resp, &api.APIError{}).Message)
			performMerge(t, createTestBranchPR(t, "test-pull-default-style").Index, map[string]any{})
		})
	})
}

func TestAPICreatePullSuccess(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	repo10 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 10})
	// repo10 have code, pulls units.
	repo11 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 11})
	// repo11 only have code unit but should still create pulls
	owner10 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo10.OwnerID})
	owner11 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo11.OwnerID})

	session := loginUser(t, owner11.Name)
	prTitle := "test pull request title " + time.Now().String()
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
	req := NewRequestWithJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner10.Name, repo10.Name), &api.CreatePullRequestOption{
		Head:  owner11.Name + ":master",
		Base:  "master",
		Title: prTitle,
	}).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusCreated)

	// Also test that AllowMaintainerEdit is true by default, the "false" case is covered by TestAPICreatePullBasePermission
	prIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{Title: prTitle})
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: prIssue.ID})
	assert.True(t, pr.AllowMaintainerEdit)

	MakeRequest(t, req, http.StatusUnprocessableEntity) // second request should fail
}

func TestAPICreatePullBasePermission(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	repo10 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 10})
	// repo10 have code, pulls units.
	repo11 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 11})
	// repo11 only have code unit but should still create pulls
	owner10 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo10.OwnerID})
	user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})

	session := loginUser(t, user4.Name)
	prTitle := "test pull request title " + time.Now().String()
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
	opts := &api.CreatePullRequestOption{
		Head:  repo11.OwnerName + ":master",
		Base:  "master",
		Title: prTitle,

		AllowMaintainerEdit: new(false),
	}
	ctx := NewAPITestContext(t, repo10.OwnerName, repo10.Name, auth_model.AccessTokenScopeWriteRepository)
	t.Run("Base non-collaborator without head write access is forbidden", func(t *testing.T) {
		req := NewRequestWithJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner10.Name, repo10.Name), &opts).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusForbidden)
	})

	t.Run("Base read collaborator without head write access is forbidden", func(t *testing.T) {
		doAPIAddCollaborator(ctx, user4.Name, perm.AccessModeRead)(t)
		req := NewRequestWithJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner10.Name, repo10.Name), &opts).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusForbidden)
	})

	t.Run("Base read collaborator with head write access can create pull request", func(t *testing.T) {
		doAPIAddCollaborator(ctx, user4.Name, perm.AccessModeRead)(t)
		headCtx := NewAPITestContext(t, repo11.OwnerName, repo11.Name, auth_model.AccessTokenScopeWriteRepository)
		doAPIAddCollaborator(headCtx, user4.Name, perm.AccessModeWrite)(t)
		req := NewRequestWithJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner10.Name, repo10.Name), &opts).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusCreated)

		// Also test that AllowMaintainerEdit is set to false, the default "true" case is covered by TestAPICreatePullSuccess
		prIssue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{Title: prTitle})
		pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{IssueID: prIssue.ID})
		assert.False(t, pr.AllowMaintainerEdit)
	})
}

func TestAPICreatePullHeadPermission(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	repo10 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 10})
	// repo10 have code, pulls units.
	repo11 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 11})
	// repo11 only have code unit but should still create pulls
	owner10 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo10.OwnerID})
	user4 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})

	session := loginUser(t, user4.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
	opts := &api.CreatePullRequestOption{
		Head:  repo11.OwnerName + ":master",
		Base:  "master",
		Title: "create a failure pr",
	}
	req := NewRequestWithJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner10.Name, repo10.Name), &opts).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusForbidden)

	// add user4 to be a collaborator to head repo with read permission
	ctx := NewAPITestContext(t, repo11.OwnerName, repo11.Name, auth_model.AccessTokenScopeWriteRepository)
	t.Run("AddUser4AsCollaboratorWithRead", doAPIAddCollaborator(ctx, user4.Name, perm.AccessModeRead))
	req = NewRequestWithJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner10.Name, repo10.Name), &opts).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusForbidden)

	// add user4 to be a collaborator to head repo with write permission
	t.Run("AddUser4AsCollaboratorWithWrite", doAPIAddCollaborator(ctx, user4.Name, perm.AccessModeWrite))
	req = NewRequestWithJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner10.Name, repo10.Name), &opts).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusCreated)
}

func TestAPICreatePullSameRepoSuccess(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})

	session := loginUser(t, owner.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

	req := NewRequestWithJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner.Name, repo.Name), &api.CreatePullRequestOption{
		Head:  owner.Name + ":pr-to-update",
		Base:  "master",
		Title: "successfully create a PR between branches of the same repository",
	}).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusCreated)
	MakeRequest(t, req, http.StatusUnprocessableEntity) // second request should fail
}

func TestAPICreatePullWithFieldsSuccess(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	// repo10 have code, pulls units.
	repo10 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 10})
	owner10 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo10.OwnerID})
	// repo11 only have code unit but should still create pulls
	repo11 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 11})
	owner11 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo11.OwnerID})

	session := loginUser(t, owner11.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

	opts := &api.CreatePullRequestOption{
		Head:      owner11.Name + ":master",
		Base:      "master",
		Title:     "create a failure pr",
		Body:      "foobaaar",
		Milestone: 5,
		Assignees: []string{owner10.Name},
		Labels:    []int64{5},
	}

	req := NewRequestWithJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner10.Name, repo10.Name), opts).
		AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusCreated)
	pull := DecodeJSON(t, resp, &api.PullRequest{})

	assert.NotNil(t, pull.Milestone)
	assert.Equal(t, opts.Milestone, pull.Milestone.ID)
	if assert.Len(t, pull.Assignees, 1) {
		assert.Equal(t, opts.Assignees[0], owner10.Name)
	}
	assert.NotNil(t, pull.Labels)
	assert.Equal(t, opts.Labels[0], pull.Labels[0].ID)
}

func TestAPICreatePullWithFieldsFailure(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	// repo10 have code, pulls units.
	repo10 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 10})
	owner10 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo10.OwnerID})
	// repo11 only have code unit but should still create pulls
	repo11 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 11})
	owner11 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo11.OwnerID})

	session := loginUser(t, owner11.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)

	opts := &api.CreatePullRequestOption{
		Head:  owner11.Name + ":master",
		Base:  "master",
		Title: "   ",
	}

	req := NewRequestWithJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner10.Name, repo10.Name), opts).
		AddTokenAuth(token)
	MakeRequest(t, req, http.StatusUnprocessableEntity)
	opts.Title = "is required"

	opts.Milestone = 666
	MakeRequest(t, req, http.StatusUnprocessableEntity)
	opts.Milestone = 5

	opts.Assignees = []string{"qweruqweroiuyqweoiruywqer"}
	MakeRequest(t, req, http.StatusUnprocessableEntity)
	opts.Assignees = []string{owner10.LoginName}

	opts.Labels = []int64{55555}
	MakeRequest(t, req, http.StatusUnprocessableEntity)
	opts.Labels = []int64{5}
}

func TestAPIEditPull(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	repo10 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 10})
	owner10 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo10.OwnerID})

	session := loginUser(t, owner10.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
	title := "create a success pr"
	req := NewRequestWithJSON(t, http.MethodPost, fmt.Sprintf("/api/v1/repos/%s/%s/pulls", owner10.Name, repo10.Name), &api.CreatePullRequestOption{
		Head:     "develop",
		Base:     "master",
		Title:    title,
		Deadline: optional.Some(new("2026-05-11T12:00:00-10:00")),
	}).AddTokenAuth(token)
	resp := MakeRequest(t, req, http.StatusCreated)
	apiPull := DecodeJSON(t, resp, &api.PullRequest{})
	assert.Equal(t, "master", apiPull.Base.Name)
	assert.Equal(t, time.Date(2026, 5, 11, 23, 59, 59, 0, setting.DefaultUILocation).Unix(), apiPull.Deadline.Unix())

	newTitle := "edit a this pr"
	newBody := "edited body"
	req = NewRequestWithJSON(t, http.MethodPatch, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d", owner10.Name, repo10.Name, apiPull.Index), &api.EditPullRequestOption{
		Base:      "feature/1",
		Title:     " " + newTitle + " ",
		Body:      &newBody,
		Milestone: optional.Some(new(int64(5))),
	}).AddTokenAuth(token)
	resp = MakeRequest(t, req, http.StatusCreated)
	apiPull = DecodeJSON(t, resp, &api.PullRequest{})
	assert.Equal(t, "feature/1", apiPull.Base.Name)
	assert.EqualValues(t, 5, apiPull.Milestone.ID)

	// check comment history
	pull := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: apiPull.ID})
	err := pull.LoadIssue(t.Context())
	assert.NoError(t, err)
	unittest.AssertExistsAndLoadBean(t, &issues_model.Comment{IssueID: pull.Issue.ID, OldTitle: title, NewTitle: newTitle})
	unittest.AssertExistsAndLoadBean(t, &issues_model.ContentHistory{IssueID: pull.Issue.ID, ContentText: newBody, IsFirstCreated: false})

	req = NewRequestWithJSON(t, http.MethodPatch, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d", owner10.Name, repo10.Name, pull.Index), &api.EditPullRequestOption{
		Base: "not-exist",
	}).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusNotFound)

	req = NewRequestWithJSON(t, http.MethodPatch, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d", owner10.Name, repo10.Name, pull.Index), map[string]any{"due_date": "2000-01-02", "milestone": 0}).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusCreated)
	issue := unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: pull.IssueID})
	assert.NotZero(t, issue.DeadlineUnix)
	assert.EqualValues(t, 5, issue.MilestoneID)

	req = NewRequestWithJSON(t, http.MethodPatch, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d", owner10.Name, repo10.Name, pull.Index), map[string]any{}).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusCreated)
	issue = unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: pull.IssueID})
	assert.NotZero(t, issue.DeadlineUnix)
	assert.EqualValues(t, 5, issue.MilestoneID)

	req = NewRequestWithJSON(t, http.MethodPatch, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d", owner10.Name, repo10.Name, pull.Index), map[string]any{"due_date": nil, "milestone": nil}).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusCreated)
	issue = unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: pull.IssueID})
	assert.Zero(t, issue.DeadlineUnix)
	assert.Zero(t, issue.MilestoneID)

	require.NoError(t, db.Insert(t.Context(), &webhook_model.Webhook{
		RepoID:      repo10.ID,
		URL:         "http://localhost/gitea-test-webhook-pull-label",
		ContentType: webhook_model.ContentTypeJSON,
		Events:      `{"send_everything":true}`,
		IsActive:    true,
	}))
	req = NewRequestWithJSON(t, http.MethodPatch, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d", owner10.Name, repo10.Name, pull.Index), &api.EditPullRequestOption{
		Labels: []int64{5},
	}).AddTokenAuth(token)
	MakeRequest(t, req, http.StatusCreated)
	unittest.AssertExistsAndLoadBean(t, &webhook_model.HookTask{EventType: webhook_module.HookEventPullRequestLabel})

	t.Run("PullContentVersion", func(t *testing.T) {
		testAPIPullContentVersion(t, pull.ID)
	})
}

func testAPIPullContentVersion(t *testing.T, pullID int64) {
	pull := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: pullID})
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: pull.BaseRepoID})
	owner := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})

	session := loginUser(t, owner.Name)
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
	urlStr := fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d", owner.Name, repo.Name, pull.Index)

	t.Run("ResponseIncludesContentVersion", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()

		req := NewRequest(t, "GET", urlStr).AddTokenAuth(token)
		resp := MakeRequest(t, req, http.StatusOK)
		apiPull := DecodeJSON(t, resp, &api.PullRequest{})
		assert.GreaterOrEqual(t, apiPull.ContentVersion, 0)
	})

	t.Run("EditWithCorrectVersion", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()

		req := NewRequest(t, "GET", urlStr).AddTokenAuth(token)
		resp := MakeRequest(t, req, http.StatusOK)
		before := DecodeJSON(t, resp, &api.PullRequest{})
		req = NewRequestWithJSON(t, "PATCH", urlStr, api.EditPullRequestOption{
			Body:           new("updated body with correct version"),
			ContentVersion: new(before.ContentVersion),
		}).AddTokenAuth(token)
		resp = MakeRequest(t, req, http.StatusCreated)
		after := DecodeJSON(t, resp, &api.PullRequest{})
		assert.Equal(t, "updated body with correct version", after.Body)
		assert.Greater(t, after.ContentVersion, before.ContentVersion)
	})

	t.Run("EditWithWrongVersion", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()
		req := NewRequestWithJSON(t, "PATCH", urlStr, api.EditPullRequestOption{
			Body:           new("should fail"),
			ContentVersion: new(99999),
		}).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusConflict)
	})

	t.Run("EditWithoutVersion", func(t *testing.T) {
		defer tests.PrintCurrentTest(t)()
		req := NewRequestWithJSON(t, "PATCH", urlStr, api.EditPullRequestOption{
			Body: new("edit without version succeeds"),
		}).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusCreated)
	})
}

func doAPIGetPullFiles(ctx APITestContext, pr *api.PullRequest, callback func(*testing.T, []*api.ChangedFile)) func(*testing.T) {
	return func(t *testing.T) {
		req := NewRequest(t, http.MethodGet, fmt.Sprintf("/api/v1/repos/%s/%s/pulls/%d/files", ctx.Username, ctx.Reponame, pr.Index)).
			AddTokenAuth(ctx.Token)
		if ctx.ExpectedCode == 0 {
			ctx.ExpectedCode = http.StatusOK
		}
		resp := ctx.Session.MakeRequest(t, req, ctx.ExpectedCode)

		files := DecodeJSON(t, resp, []*api.ChangedFile{})

		if callback != nil {
			callback(t, files)
		}
	}
}

func TestAPIViewPullFilesWithHeadRepoDeleted(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		baseRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		user1 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})

		ctx := NewAPITestContext(t, "user1", baseRepo.Name, auth_model.AccessTokenScopeAll)

		doAPIForkRepository(ctx, "user2")(t)

		forkedRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ForkID: baseRepo.ID, OwnerName: "user1"})

		// add a new file to the forked repo
		addFileToForkedResp, err := files_service.ChangeRepoFiles(t.Context(), forkedRepo, user1, &files_service.ChangeRepoFilesOptions{
			Files: []*files_service.ChangeRepoFile{
				{
					Operation:     "create",
					TreePath:      "file_1.txt",
					ContentReader: strings.NewReader("file1"),
				},
			},
			Message:   "add file1",
			OldBranch: "master",
			NewBranch: "fork-branch-1",
			Author: &files_service.IdentityOptions{
				GitUserName:  user1.Name,
				GitUserEmail: user1.Email,
			},
			Committer: &files_service.IdentityOptions{
				GitUserName:  user1.Name,
				GitUserEmail: user1.Email,
			},
			Dates: &files_service.CommitDateOptions{
				Author:    time.Now(),
				Committer: time.Now(),
			},
		})
		assert.NoError(t, err)
		assert.NotEmpty(t, addFileToForkedResp)

		// create Pull
		pullIssue := &issues_model.Issue{
			RepoID:   baseRepo.ID,
			Title:    "Test pull-request-target-event",
			PosterID: user1.ID,
			Poster:   user1,
			IsPull:   true,
		}
		pullRequest := &issues_model.PullRequest{
			HeadRepoID: forkedRepo.ID,
			BaseRepoID: baseRepo.ID,
			HeadBranch: "fork-branch-1",
			BaseBranch: "master",
			HeadRepo:   forkedRepo,
			BaseRepo:   baseRepo,
			Type:       issues_model.PullRequestGitea,
		}

		prOpts := &pull_service.NewPullRequestOptions{Repo: baseRepo, Issue: pullIssue, PullRequest: pullRequest}
		basePerm, err := access_model.GetDoerRepoPermission(t.Context(), prOpts.Repo, prOpts.Issue.Poster)
		require.NoError(t, err)
		err = pull_service.NewPullRequest(t.Context(), basePerm, prOpts)
		assert.NoError(t, err)
		pr := convert.ToAPIPullRequest(t.Context(), pullRequest, user1)

		ctx = NewAPITestContext(t, "user2", baseRepo.Name, auth_model.AccessTokenScopeAll)
		doAPIGetPullFiles(ctx, pr, func(t *testing.T, files []*api.ChangedFile) {
			if assert.Len(t, files, 1) {
				assert.Equal(t, "file_1.txt", files[0].Filename)
				assert.Empty(t, files[0].PreviousFilename)
				assert.Equal(t, 1, files[0].Additions)
				assert.Equal(t, 1, files[0].Changes)
				assert.Equal(t, 0, files[0].Deletions)
				assert.Equal(t, "added", files[0].Status)
			}
		})(t)

		// delete the head repository of the pull request
		forkCtx := NewAPITestContext(t, "user1", forkedRepo.Name, auth_model.AccessTokenScopeAll)
		doAPIDeleteRepository(forkCtx)(t)

		doAPIGetPullFiles(ctx, pr, func(t *testing.T, files []*api.ChangedFile) {
			if assert.Len(t, files, 1) {
				assert.Equal(t, "file_1.txt", files[0].Filename)
				assert.Empty(t, files[0].PreviousFilename)
				assert.Equal(t, 1, files[0].Additions)
				assert.Equal(t, 1, files[0].Changes)
				assert.Equal(t, 0, files[0].Deletions)
				assert.Equal(t, "added", files[0].Status)
			}
		})(t)
	})
}

func TestAPIPullViewedFiles(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	pr, err := issues_model.GetPullRequestByIndex(t.Context(), 1, 3)
	require.NoError(t, err)
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "user2"})
	token := getUserToken(t, "user2", auth_model.AccessTokenScopeWriteRepository)
	url := "/api/v1/repos/user2/repo1/pulls/3/viewed-files"

	viewed := DecodeJSON(t, MakeRequest(t, NewRequest(t, http.MethodGet, url).AddTokenAuth(token), http.StatusOK), &api.PullRequestViewedFiles{})
	assert.Empty(t, viewed.CommitSHA)
	assert.Empty(t, viewed.Files)

	req := NewRequestWithJSON(t, http.MethodPut, url, &api.UpdatePullRequestViewedFilesOption{
		Files: map[string]bool{"README.md": true, "src/main.go": true},
	}).AddTokenAuth(token)
	viewed = DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.PullRequestViewedFiles{})
	headCommitSHA := viewed.CommitSHA
	require.NotEmpty(t, headCommitSHA)
	assert.Equal(t, map[string]string{"README.md": "viewed", "src/main.go": "viewed"}, viewed.Files)

	viewed = DecodeJSON(t, MakeRequest(t, NewRequest(t, http.MethodGet, url).AddTokenAuth(token), http.StatusOK), &api.PullRequestViewedFiles{})
	assert.Equal(t, map[string]string{"README.md": "viewed", "src/main.go": "viewed"}, viewed.Files)

	req = NewRequestWithJSON(t, http.MethodPut, url, &api.UpdatePullRequestViewedFilesOption{
		Files: map[string]bool{"src/main.go": false},
	}).AddTokenAuth(token)
	viewed = DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.PullRequestViewedFiles{})
	assert.Equal(t, map[string]string{"README.md": "viewed"}, viewed.Files)

	// has-changed is returned even though it cannot be set through the API
	_, err = pull_model.UpdateReviewState(t.Context(), user2.ID, pr.ID, headCommitSHA, map[string]pull_model.ViewedState{
		"changed.go":  pull_model.HasChanged,
		"unviewed.go": pull_model.Unviewed,
	})
	require.NoError(t, err)
	viewed = DecodeJSON(t, MakeRequest(t, NewRequest(t, http.MethodGet, url).AddTokenAuth(token), http.StatusOK), &api.PullRequestViewedFiles{})
	assert.Equal(t, headCommitSHA, viewed.CommitSHA)
	assert.Equal(t, map[string]string{"README.md": "viewed", "changed.go": "has-changed"}, viewed.Files)

	// explicit head_commit_sha is respected
	otherCommit := strings.Repeat("c", 40)
	req = NewRequestWithJSON(t, http.MethodPut, url, &api.UpdatePullRequestViewedFilesOption{
		Files:         map[string]bool{"other.go": true},
		HeadCommitSHA: otherCommit,
	}).AddTokenAuth(token)
	viewed = DecodeJSON(t, MakeRequest(t, req, http.StatusOK), &api.PullRequestViewedFiles{})
	assert.Equal(t, otherCommit, viewed.CommitSHA)
	assert.Equal(t, "viewed", viewed.Files["other.go"])
}
