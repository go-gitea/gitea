// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"testing"

	auth_model "gitea.dev/models/auth"
	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	unit_model "gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	repo_module "gitea.dev/modules/repository"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	pull_service "gitea.dev/services/pull"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testPullCreate(t *testing.T, session *TestSession, user, repo string, toSelf bool, targetBranch, sourceBranch, title string) *httptest.ResponseRecorder {
	req := NewRequest(t, "GET", "/"+path.Join(user, repo))
	resp := session.MakeRequest(t, req, http.StatusOK)

	// Click the PR button to create a pull
	htmlDoc := NewHTMLParser(t, resp.Body)
	link, exists := htmlDoc.doc.Find("#new-pull-request").Attr("href")
	assert.True(t, exists, "The template has changed")

	targetUser := strings.Split(link, "/")[1]
	if toSelf && targetUser != user {
		link = strings.Replace(link, targetUser, user, 1)
	}

	if targetBranch != "master" {
		link = strings.Replace(link, "master...", targetBranch+"...", 1)
	}
	if sourceBranch != "master" {
		if targetUser == user {
			link = strings.Replace(link, "...master", "..."+sourceBranch, 1)
		} else {
			link = strings.Replace(link, ":master", ":"+sourceBranch, 1)
		}
	}

	req = NewRequest(t, "GET", link)
	resp = session.MakeRequest(t, req, http.StatusOK)

	// Submit the form for creating the pull
	htmlDoc = NewHTMLParser(t, resp.Body)
	link, exists = htmlDoc.doc.Find("form#new-issue").Attr("action")
	assert.True(t, exists, "The template has changed")
	req = NewRequestWithValues(t, "POST", link, map[string]string{
		"title": title,
	})
	resp = session.MakeRequest(t, req, http.StatusOK)
	return resp
}

type createPullRequestOptions struct {
	BaseRepoOwner string
	BaseRepoName  string
	BaseBranch    string
	HeadRepoOwner string
	HeadRepoName  string
	HeadBranch    string
	Title         string
	ReviewerIDs   string // comma-separated list of user IDs
}

func (opts createPullRequestOptions) IsValid() bool {
	return opts.BaseRepoOwner != "" && opts.BaseRepoName != "" && opts.BaseBranch != "" &&
		opts.HeadBranch != "" && opts.Title != ""
}

func testPullCreateDirectly(t *testing.T, session *TestSession, opts createPullRequestOptions) *httptest.ResponseRecorder {
	if !opts.IsValid() {
		t.Fatal("Invalid pull request options")
	}

	headCompare := opts.HeadBranch
	if opts.HeadRepoOwner != "" {
		if opts.HeadRepoName != "" {
			headCompare = fmt.Sprintf("%s/%s:%s", opts.HeadRepoOwner, opts.HeadRepoName, opts.HeadBranch)
		} else {
			headCompare = fmt.Sprintf("%s:%s", opts.HeadRepoOwner, opts.HeadBranch)
		}
	}
	req := NewRequest(t, "GET", fmt.Sprintf("/%s/%s/compare/%s...%s", opts.BaseRepoOwner, opts.BaseRepoName, opts.BaseBranch, headCompare))
	resp := session.MakeRequest(t, req, http.StatusOK)

	// Submit the form for creating the pull
	htmlDoc := NewHTMLParser(t, resp.Body)
	link, exists := htmlDoc.doc.Find("form#new-issue").Attr("action")
	assert.True(t, exists, "The template has changed")
	params := map[string]string{
		"title": opts.Title,
	}
	if opts.ReviewerIDs != "" {
		params["reviewer_ids"] = opts.ReviewerIDs
	}
	req = NewRequestWithValues(t, "POST", link, params)
	resp = session.MakeRequest(t, req, http.StatusOK)
	return resp
}

func testPullCreateForbidden(t *testing.T, session *TestSession, baseRepoOwner, baseRepoName, baseBranch, headRepoOwner, headRepoName, headBranch, title string) *httptest.ResponseRecorder {
	headCompare := headBranch
	if headRepoOwner != "" {
		if headRepoName != "" {
			headCompare = fmt.Sprintf("%s/%s:%s", headRepoOwner, headRepoName, headBranch)
		} else {
			headCompare = fmt.Sprintf("%s:%s", headRepoOwner, headBranch)
		}
	}
	req := NewRequest(t, "GET", fmt.Sprintf("/%s/%s/compare/%s...%s", baseRepoOwner, baseRepoName, baseBranch, headCompare))
	resp := session.MakeRequest(t, req, http.StatusOK)

	// Submit the form for creating the pull
	htmlDoc := NewHTMLParser(t, resp.Body)
	link, exists := htmlDoc.doc.Find("form#new-issue").Attr("action")
	assert.True(t, exists, "The template has changed")
	req = NewRequestWithValues(t, "POST", link, map[string]string{
		"title": title,
	})
	resp = session.MakeRequest(t, req, http.StatusForbidden)
	return resp
}

func TestPullCreate(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		session := loginUser(t, "user1")
		testRepoFork(t, session, "user2", "repo1", "user1", "repo1", "")
		testEditFile(t, session, "user1", "repo1", "master", "README.md", "Hello, World (Edited)\n")
		repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerName: "user2", Name: "repo1"})
		assert.Equal(t, 3, repo1.NumPulls)
		assert.Equal(t, 3, repo1.NumOpenPulls)
		resp := testPullCreate(t, session, "user1", "repo1", false, "master", "master", "This is a pull title")

		repo1 = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerName: "user2", Name: "repo1"})
		assert.Equal(t, 4, repo1.NumPulls)
		assert.Equal(t, 4, repo1.NumOpenPulls)

		// check the redirected URL
		url := test.RedirectURL(resp)
		assert.Regexp(t, "^/user2/repo1/pulls/[0-9]*$", url)

		// test create the pull request again and it should fail now
		link := "/user2/repo1/compare/master...user1/repo1:master"
		req := NewRequestWithValues(t, "POST", link+"?lang=de-DE", map[string]string{
			"title": "This is a pull title",
		})
		resp = session.MakeRequest(t, req, http.StatusBadRequest)
		errorMessage := test.ParseJSONError(resp.Body.Bytes()).ErrorMessage
		assert.Contains(t, errorMessage, `<a href="`+url+`">user2/repo1#`+path.Base(url)+`</a>`)
		assert.NotContains(t, errorMessage, "%!")

		// check .diff can be accessed and matches performed change
		req = NewRequest(t, "GET", url+".diff")
		resp = session.MakeRequest(t, req, http.StatusOK)
		assert.Regexp(t, `\+Hello, World \(Edited\)`, resp.Body)
		assert.Regexp(t, "^diff", resp.Body)
		assert.NotRegexp(t, "diff.*diff", resp.Body) // not two diffs, just one

		// check .patch can be accessed and matches performed change
		req = NewRequest(t, "GET", url+".patch")
		resp = session.MakeRequest(t, req, http.StatusOK)
		assert.Regexp(t, `\+Hello, World \(Edited\)`, resp.Body)
		assert.Regexp(t, "diff", resp.Body)
		assert.Regexp(t, `Subject: \[PATCH\] Update README.md`, resp.Body)
		assert.NotRegexp(t, "diff.*diff", resp.Body) // not two diffs, just one

		testIssueClose(t, session, "user2", "repo1", path.Base(url))
		newURL := test.RedirectURL(session.MakeRequest(t, NewRequestWithValues(t, "POST", link, map[string]string{"title": "This is a pull title"}), http.StatusOK))
		req = NewRequestWithValues(t, "POST", url+"/comments?lang=de-DE", map[string]string{"status": "reopen"})
		session.MakeRequest(t, req, http.StatusOK)
		errorMessage = session.GetCookieFlashMessage().ErrorMsg
		assert.Contains(t, errorMessage, `<a href="`+newURL+`">#`+path.Base(newURL)+`</a>`)
		assert.NotContains(t, errorMessage, "%!")

		req = NewRequestWithJSON(t, "PATCH", "/api/v1/repos/user2/repo1/pulls/"+path.Base(url), &api.EditPullRequestOption{State: new("open")}).AddTokenAuth(getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository))
		MakeRequest(t, req, http.StatusConflict)
	})
}

func TestPullReopenSyncsHead(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, _ *url.URL) {
		ownerSession, posterSession := loginUser(t, "user2"), loginUser(t, "user4")
		ownerToken := getTokenForLoggedInUser(t, ownerSession, auth_model.AccessTokenScopeWriteRepository)
		posterToken := getTokenForLoggedInUser(t, posterSession, auth_model.AccessTokenScopeWriteRepository)
		MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/repos/user2/repo1/branch_protections", &api.CreateBranchProtectionOption{
			RuleName: "master", RequiredApprovals: 1, DismissStaleApprovals: true,
		}).AddTokenAuth(ownerToken), http.StatusCreated)

		testRepoFork(t, posterSession, "user2", "repo1", "user4", "repo1", "")
		testEditFile(t, posterSession, "user4", "repo1", "master", "README.md", "approved\n")
		pullURL := test.RedirectURL(testPullCreate(t, posterSession, "user4", "repo1", false, "master", "master", "reopen"))
		index := path.Base(pullURL)
		apiURL := "/api/v1/repos/user2/repo1/pulls/" + index
		repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{BaseRepoID: 1, HeadBranch: "master", BaseBranch: "master"})
		pushes := unittest.GetCount(t, &issues_model.Comment{IssueID: pr.IssueID, Type: issues_model.CommentTypePullRequestPush})

		reopenWeb := func(t *testing.T) {
			posterSession.MakeRequest(t, NewRequestWithValues(t, "POST", pullURL+"/comments", map[string]string{"status": "reopen"}), http.StatusOK)
		}
		reopens := []struct {
			name   string
			reopen func(t *testing.T)
		}{
			{"Web", reopenWeb},
			{"API", func(t *testing.T) {
				MakeRequest(t, NewRequestWithJSON(t, "PATCH", apiURL, &api.EditPullRequestOption{State: new("open")}).AddTokenAuth(posterToken), http.StatusCreated)
			}},
			{"Bulk", func(t *testing.T) {
				ownerSession.MakeRequest(t, NewRequestWithValues(t, "POST", "/user2/repo1/issues/status", map[string]string{
					"action": "open", "issue_ids": strconv.FormatInt(pr.IssueID, 10),
				}), http.StatusOK)
			}},
		}
		var approvedCommitID string
		for i, tc := range reopens {
			t.Run(tc.name, func(t *testing.T) {
				var err error
				approvedCommitID, err = git.GetFullCommitID(t.Context(), repo1, pr.GetGitHeadRefName())
				require.NoError(t, err)
				testSubmitReview(t, ownerSession, "user2", "repo1", index, approvedCommitID, "approve", http.StatusOK)
				review := unittest.AssertExistsAndLoadBean(t, &issues_model.Review{IssueID: pr.IssueID, CommitID: approvedCommitID, Type: issues_model.ReviewTypeApprove})
				assert.False(t, review.Stale || review.Dismissed)

				testIssueClose(t, posterSession, "user2", "repo1", index)
				testEditFile(t, posterSession, "user4", "repo1", "master", "README.md", "not approved "+tc.name+"\n")
				tc.reopen(t)

				assert.False(t, unittest.AssertExistsAndLoadBean(t, &issues_model.Issue{ID: pr.IssueID}).IsClosed)
				headCommitID, err := git.GetFullCommitID(t.Context(), repo1, pr.GetGitHeadRefName())
				require.NoError(t, err)
				assert.Equal(t, unittest.AssertExistsAndLoadBean(t, &git_model.Branch{RepoID: pr.HeadRepoID, Name: "master"}).CommitID, headCommitID)
				review = unittest.AssertExistsAndLoadBean(t, &issues_model.Review{ID: review.ID})
				assert.True(t, review.Stale)
				assert.True(t, review.Dismissed)
				unittest.AssertCount(t, &issues_model.Comment{IssueID: pr.IssueID, Type: issues_model.CommentTypePullRequestPush, PosterID: 4}, pushes+i+1)
			})
		}

		t.Run("ClosedBeforePushIsProcessed", func(t *testing.T) {
			commitID, err := git.GetFullCommitID(t.Context(), repo1, pr.GetGitHeadRefName())
			require.NoError(t, err)
			testSubmitReview(t, ownerSession, "user2", "repo1", index, commitID, "approve", http.StatusOK)
			testIssueClose(t, posterSession, "user2", "repo1", index)
			testEditFile(t, posterSession, "user4", "repo1", "master", "README.md", "not approved, head ref moved\n")
			require.NoError(t, pull_service.PushToBaseRepo(t.Context(), pr)) // the push hook moves the head ref before the queued push task handles the reviews
			reopenWeb(t)
			review := unittest.AssertExistsAndLoadBean(t, &issues_model.Review{IssueID: pr.IssueID, CommitID: commitID, Type: issues_model.ReviewTypeApprove})
			assert.True(t, review.Stale)
			assert.True(t, review.Dismissed)
		})

		t.Run("MergeNeedsSyncedHead", func(t *testing.T) {
			require.NoError(t, git.UpdateRef(t.Context(), repo1, pr.GetGitHeadRefName(), approvedCommitID))
			headCommitID := unittest.AssertExistsAndLoadBean(t, &git_model.Branch{RepoID: pr.HeadRepoID, Name: "master"}).CommitID
			for _, expected := range []string{"", headCommitID} {
				err := pull_service.Merge(t.Context(), pr.ID, unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2}), repo_model.MergeStyleMerge, expected, "merge", false)
				assert.True(t, pull_service.IsErrSHADoesNotMatch(err), "%v", err)
			}
		})
	})
}

func TestPullHeadNotSyncedWithoutPosterAccess(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, _ *url.URL) {
		ownerSession, posterSession := loginUser(t, "user2"), loginUser(t, "user4")
		ownerToken := getTokenForLoggedInUser(t, ownerSession, auth_model.AccessTokenScopeWriteRepository)
		posterToken := getTokenForLoggedInUser(t, posterSession, auth_model.AccessTokenScopeWriteRepository)
		testRepoFork(t, posterSession, "user2", "repo1", "user4", "repo1", "")
		testEditFile(t, ownerSession, "user2", "repo1", "master", "README.md", "public\n")
		MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/repos/user4/repo1/pulls", &api.CreatePullRequestOption{
			Head: "user2:master", Base: "master", Title: "keeps following the head",
		}).AddTokenAuth(posterToken), http.StatusCreated)
		fork := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerName: "user4", Name: "repo1"})
		pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{BaseRepoID: fork.ID})
		publicCommitID, err := git.GetFullCommitID(t.Context(), fork, pr.GetGitHeadRefName())
		require.NoError(t, err)

		MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/user2/repo1", &api.EditRepoOption{Private: new(true)}).AddTokenAuth(ownerToken), http.StatusOK)
		assertNotCopied := func(t *testing.T) {
			privateCommitID := unittest.AssertExistsAndLoadBean(t, &git_model.Branch{RepoID: 1, Name: "master"}).CommitID
			assert.NotEqual(t, publicCommitID, privateCommitID)
			headCommitID, err := git.GetFullCommitID(t.Context(), fork, pr.GetGitHeadRefName())
			require.NoError(t, err)
			assert.Equal(t, publicCommitID, headCommitID)
			MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user4/repo1/git/commits/"+privateCommitID).AddTokenAuth(posterToken), http.StatusNotFound)
		}

		t.Run("Push", func(t *testing.T) {
			testEditFile(t, ownerSession, "user2", "repo1", "master", "README.md", "private\n")
			assertNotCopied(t)
		})
		t.Run("ConflictCheck", func(t *testing.T) {
			testEditFile(t, posterSession, "user4", "repo1", "master", "README.md", "a push to the base branch\n")
			assertNotCopied(t)
		})
		t.Run("Reopen", func(t *testing.T) {
			pullURL := "/api/v1/repos/user4/repo1/pulls/" + strconv.FormatInt(pr.Index, 10)
			MakeRequest(t, NewRequestWithJSON(t, "PATCH", pullURL, &api.EditPullRequestOption{State: new("closed")}).AddTokenAuth(posterToken), http.StatusCreated)
			MakeRequest(t, NewRequestWithJSON(t, "PATCH", pullURL, &api.EditPullRequestOption{State: new("open")}).AddTokenAuth(posterToken), http.StatusForbidden)
			assertNotCopied(t)
		})
	})
}

func testUIDeleteBranch(t *testing.T, session *TestSession, ownerName, repoName, branchName string) {
	relURL := "/" + path.Join(ownerName, repoName, "branches")
	req := NewRequestWithValues(t, "POST", relURL+"/delete", map[string]string{
		"name": branchName,
	})
	session.MakeRequest(t, req, http.StatusOK)
}

func testDeleteRepository(t *testing.T, session *TestSession, ownerName, repoName string) {
	relURL := "/" + path.Join(ownerName, repoName, "settings")
	req := NewRequestWithValues(t, "POST", relURL+"?action=delete", map[string]string{
		"repo_name": ownerName + "/" + repoName,
	})
	resp := session.MakeRequest(t, req, http.StatusOK)
	assert.NotNil(t, test.ParseJSONRedirect(resp.Body.Bytes()).Redirect)
}

func TestPullBranchDelete(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		defer tests.PrepareTestEnv(t)()

		session := loginUser(t, "user1")
		testRepoFork(t, session, "user2", "repo1", "user1", "repo1", "")
		testCreateBranch(t, session, "user1", "repo1", "branch/master", "master1", http.StatusSeeOther)
		testEditFile(t, session, "user1", "repo1", "master1", "README.md", "Hello, World (Edited)\n")
		resp := testPullCreate(t, session, "user1", "repo1", false, "master", "master1", "This is a pull title")

		// check the redirected URL
		url := test.RedirectURL(resp)
		assert.Regexp(t, "^/user2/repo1/pulls/[0-9]*$", url)
		req := NewRequest(t, "GET", url)
		session.MakeRequest(t, req, http.StatusOK)

		// delete head branch and confirm pull page is ok
		testUIDeleteBranch(t, session, "user1", "repo1", "master1")
		req = NewRequest(t, "GET", url)
		session.MakeRequest(t, req, http.StatusOK)

		// delete head repository and confirm pull page is ok
		testDeleteRepository(t, session, "user1", "repo1")
		req = NewRequest(t, "GET", url)
		session.MakeRequest(t, req, http.StatusOK)
	})
}

/*
Setup:
The base repository is: user2/repo1
Fork repository to: user1/repo1
Push extra commit to: user2/repo1, which changes README.md
Create a PR on user1/repo1

Test checks:
Check if pull request can be created from base to the fork repository.
*/
func TestPullCreatePrFromBaseToFork(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		sessionFork := loginUser(t, "user1")
		testRepoFork(t, sessionFork, "user2", "repo1", "user1", "repo1", "")

		// Edit base repository
		sessionBase := loginUser(t, "user2")
		testEditFile(t, sessionBase, "user2", "repo1", "master", "README.md", "Hello, World (Edited)\n")

		// Create a PR
		resp := testPullCreateDirectly(t, sessionFork, createPullRequestOptions{
			BaseRepoOwner: "user1",
			BaseRepoName:  "repo1",
			BaseBranch:    "master",
			HeadRepoOwner: "user2",
			HeadRepoName:  "repo1",
			HeadBranch:    "master",
			Title:         "This is a pull title",
		})
		// check the redirected URL
		assert.Regexp(t, "^/user1/repo1/pulls/[0-9]*$", test.RedirectURL(resp))
	})
}

func TestCreatePullRequestFromNestedOrgForks(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, _ *url.URL) {
		session := loginUser(t, "user1")
		token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository, auth_model.AccessTokenScopeWriteOrganization)

		const (
			baseOrg     = "test-fork-org1"
			midForkOrg  = "test-fork-org2"
			leafForkOrg = "test-fork-org3"
			repoName    = "test-fork-repo"
			patchBranch = "teabot-patch-1"
		)

		createOrg := func(name string) {
			req := NewRequestWithJSON(t, "POST", "/api/v1/orgs", &api.CreateOrgOption{
				UserName:   name,
				Visibility: "public",
			}).AddTokenAuth(token)
			MakeRequest(t, req, http.StatusCreated)
		}

		createOrg(baseOrg)
		createOrg(midForkOrg)
		createOrg(leafForkOrg)

		req := NewRequestWithJSON(t, "POST", fmt.Sprintf("/api/v1/orgs/%s/repos", baseOrg), &api.CreateRepoOption{
			Name:          repoName,
			AutoInit:      true,
			DefaultBranch: "main",
			Private:       false,
			Readme:        "Default",
		}).AddTokenAuth(token)
		resp := MakeRequest(t, req, http.StatusCreated)
		baseRepo := DecodeJSON(t, resp, &api.Repository{})
		assert.Equal(t, "main", baseRepo.DefaultBranch)

		forkIntoOrg := func(srcOrg, dstOrg string) api.Repository {
			req := NewRequestWithJSON(t, "POST", fmt.Sprintf("/api/v1/repos/%s/%s/forks", srcOrg, repoName), &api.CreateForkOption{
				Organization: new(dstOrg),
			}).AddTokenAuth(token)
			resp := MakeRequest(t, req, http.StatusAccepted)
			forkRepo := DecodeJSON(t, resp, &api.Repository{})
			assert.NotNil(t, forkRepo.Owner)
			if forkRepo.Owner != nil {
				assert.Equal(t, dstOrg, forkRepo.Owner.UserName)
			}
			return *forkRepo
		}

		forkIntoOrg(baseOrg, midForkOrg)
		forkIntoOrg(midForkOrg, leafForkOrg)

		req = NewRequestWithJSON(t, "POST", fmt.Sprintf("/api/v1/repos/%s/%s/contents/%s", leafForkOrg, repoName, "patch-from-org3.txt"), &api.CreateFileOptions{
			FileOptions: api.FileOptions{
				BranchName:    "main",
				NewBranchName: patchBranch,
				Message:       "create patch from org3",
			},
			ContentBase64: base64.StdEncoding.EncodeToString([]byte("patch content")),
		}).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusCreated)

		contributor := loginUser(t, "user4")
		contributorToken := getTokenForLoggedInUser(t, contributor, auth_model.AccessTokenScopeWriteRepository)
		req = NewRequestWithJSON(t, "PUT", fmt.Sprintf("/api/v1/repos/%s/%s/collaborators/user4", leafForkOrg, repoName), api.AddCollaboratorOption{
			Permission: new(api.RepoWritePermissionWrite),
		}).AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4})
		base := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: baseRepo.ID})
		permission, err := access_model.GetDoerRepoPermission(t.Context(), base, user)
		require.NoError(t, err)
		require.False(t, permission.CanWrite(unit_model.TypeCode))
		require.False(t, repo_model.HasForkedRepo(t.Context(), user.ID, base.ID))

		t.Run("Reader can create pull request from nested fork", func(t *testing.T) {
			req := NewRequest(t, "GET", fmt.Sprintf("/%s/%s/compare/main...%s:%s", baseOrg, repoName, leafForkOrg, patchBranch))
			resp := contributor.MakeRequest(t, req, http.StatusOK)
			assert.Equal(t, 1, NewHTMLParser(t, resp.Body).doc.Find("form#new-issue").Length())
		})

		t.Run("Member restriction hides pull request creation form from reader", func(t *testing.T) {
			updateRepoPullRequestConfig(t, base.ID, func(c *repo_model.PullRequestsConfig) { c.CreationRestriction = repo_model.CreationRestrictionMember })
			defer updateRepoPullRequestConfig(t, base.ID, func(c *repo_model.PullRequestsConfig) { c.CreationRestriction = repo_model.CreationRestrictionReader })

			req := NewRequest(t, "GET", fmt.Sprintf("/%s/%s/compare/main...%s:%s", baseOrg, repoName, leafForkOrg, patchBranch))
			resp := contributor.MakeRequest(t, req, http.StatusOK)
			assert.Zero(t, NewHTMLParser(t, resp.Body).doc.Find("form#new-issue").Length())
		})

		t.Run("Reader can create pull request from nested fork via API", func(t *testing.T) {
			prPayload := map[string]string{
				"head":  fmt.Sprintf("%s:%s", leafForkOrg, patchBranch),
				"base":  "main",
				"title": "test creating pull from test-fork-org3 to test-fork-org1",
			}
			req := NewRequestWithJSON(t, "POST", fmt.Sprintf("/api/v1/repos/%s/%s/pulls", baseOrg, repoName), prPayload).AddTokenAuth(contributorToken)
			resp := MakeRequest(t, req, http.StatusCreated)
			pr := DecodeJSON(t, resp, &api.PullRequest{})
			assert.Equal(t, prPayload["title"], pr.Title)
			if assert.NotNil(t, pr.Head) {
				assert.Equal(t, patchBranch, pr.Head.Ref)
				if assert.NotNil(t, pr.Head.Repository) {
					assert.Equal(t, fmt.Sprintf("%s/%s", leafForkOrg, repoName), pr.Head.Repository.FullName)
				}
			}
			if assert.NotNil(t, pr.Base) {
				assert.Equal(t, "main", pr.Base.Ref)
				if assert.NotNil(t, pr.Base.Repository) {
					assert.Equal(t, fmt.Sprintf("%s/%s", baseOrg, repoName), pr.Base.Repository.FullName)
				}
			}
		})
	})
}

func TestPullCreateParallel(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		sessionFork := loginUser(t, "user1")
		testRepoFork(t, sessionFork, "user2", "repo1", "user1", "repo1", "")

		repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerName: "user2", Name: "repo1"})
		assert.Equal(t, 3, repo1.NumPulls)
		assert.Equal(t, 3, repo1.NumOpenPulls)

		var wg sync.WaitGroup
		for i := range 5 {
			wg.Go(func() {
				branchName := fmt.Sprintf("new-branch-%d", i)
				testEditFileToNewBranch(t, sessionFork, "user1", "repo1", "master", branchName, "README.md", fmt.Sprintf("Hello, World (Edited) %d\n", i))

				// Create a PR
				resp := testPullCreateDirectly(t, sessionFork, createPullRequestOptions{
					BaseRepoOwner: "user2",
					BaseRepoName:  "repo1",
					BaseBranch:    "master",
					HeadRepoOwner: "user1",
					HeadRepoName:  "repo1",
					HeadBranch:    branchName,
					Title:         fmt.Sprintf("This is a pull title %d", i),
				})
				// check the redirected URL
				url := test.RedirectURL(resp)
				assert.Regexp(t, "^/user2/repo1/pulls/[0-9]*$", url)
			})
		}
		wg.Wait()

		repo1 = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerName: "user2", Name: "repo1"})
		assert.Equal(t, 8, repo1.NumPulls)
		assert.Equal(t, 8, repo1.NumOpenPulls)
	})
}

func TestCreateAgitPullWithReadPermission(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		dstPath := t.TempDir()

		u.Path = "user2/repo1.git"
		u.User = url.UserPassword("user4", userPassword)

		doGitClone(dstPath, u)(t)
		doGitCheckoutWriteFileCommit(localGitAddCommitOptions{
			LocalRepoPath:   dstPath,
			CheckoutBranch:  "master",
			TreeFilePath:    "new-file-for-agit.txt",
			TreeFileContent: "temp content",
		})(t)

		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerName: "user2", Name: "repo1"})
		assert.Equal(t, 3, repo.NumPulls)
		assert.Equal(t, 3, repo.NumOpenPulls)

		err := gitcmd.NewCommand("push", "origin", "HEAD:refs/for/master", "-o").
			AddDynamicArguments("topic=test-topic").
			WithDir(dstPath).
			RunWithStderr(t.Context())
		assert.NoError(t, err)

		repo = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerName: "user2", Name: "repo1"})
		assert.Equal(t, 4, repo.NumPulls)
		assert.Equal(t, 4, repo.NumOpenPulls)
	})
}

/*
Setup: user2 has repository, user1 forks it
---

1. User2 blocks User1
2. User1 adds changes to fork
3. User1 attempts to create a pull request
4. User1 sees alert that the action is not allowed because of the block
*/
func TestCreatePullWhenBlocked(t *testing.T) {
	RepoOwner := "user2"
	ForkOwner := "user16"
	onGiteaRun(t, func(t *testing.T, u *url.URL) {
		// Setup
		// User1 forks repo1 from User2
		sessionFork := loginUser(t, ForkOwner)
		testRepoFork(t, sessionFork, RepoOwner, "repo1", ForkOwner, "forkrepo1", "")

		// 1. User2 blocks user1
		// sessionBase := loginUser(t, "user2")
		token := getUserToken(t, RepoOwner, auth_model.AccessTokenScopeWriteUser)

		req := NewRequest(t, "GET", "/api/v1/user/blocks/"+ForkOwner).
			AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNotFound)
		req = NewRequest(t, "PUT", "/api/v1/user/blocks/"+ForkOwner).
			AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)

		// 2. User1 adds changes to fork
		testEditFile(t, sessionFork, ForkOwner, "forkrepo1", "master", "README.md", "Hello, World (Edited)\n")

		// 3. User1 attempts to create a pull request
		resp := testPullCreateForbidden(t, sessionFork, RepoOwner, "repo1", "master", ForkOwner, "forkrepo1", "master", "This is a pull title")
		assert.Equal(t, "Cannot create an issue or pull request because you are blocked by the repository owner.", test.ParseJSONError(resp.Body.Bytes()).ErrorMessage)

		// Teardown
		// Unblock user
		req = NewRequest(t, "DELETE", "/api/v1/user/blocks/"+ForkOwner).
			AddTokenAuth(token)
		MakeRequest(t, req, http.StatusNoContent)
	})
}

func TestPullPushWithoutPosterAccessDismissesApproval(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, _ *url.URL) {
		ownerSession, posterSession, reviewerSession := loginUser(t, "user2"), loginUser(t, "user4"), loginUser(t, "user1")
		ownerToken := getTokenForLoggedInUser(t, ownerSession, auth_model.AccessTokenScopeWriteRepository)
		posterToken := getTokenForLoggedInUser(t, posterSession, auth_model.AccessTokenScopeWriteRepository)
		testRepoFork(t, posterSession, "user2", "repo1", "user4", "repo1", "")
		MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/repos/user4/repo1/branch_protections", &api.CreateBranchProtectionOption{
			RuleName: "master", RequiredApprovals: 1, DismissStaleApprovals: true,
		}).AddTokenAuth(posterToken), http.StatusCreated)
		testEditFile(t, ownerSession, "user2", "repo1", "master", "README.md", "approved\n")
		MakeRequest(t, NewRequestWithJSON(t, "POST", "/api/v1/repos/user4/repo1/pulls", &api.CreatePullRequestOption{
			Head: "user2:master", Base: "master", Title: "approved",
		}).AddTokenAuth(posterToken), http.StatusCreated)

		headRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
		baseRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerName: "user4", Name: "repo1"})
		pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{BaseRepoID: baseRepo.ID})
		approvedCommitID, err := git.GetFullCommitID(t.Context(), baseRepo, pr.GetGitHeadRefName())
		require.NoError(t, err)
		testSubmitReview(t, reviewerSession, "user4", "repo1", strconv.FormatInt(pr.Index, 10), approvedCommitID, "approve", http.StatusOK)

		pushEmptyCommit := func(t *testing.T) *issues_model.Review {
			headCommitID, err := git.GetBranchCommitID(t.Context(), headRepo, "master")
			require.NoError(t, err)
			commitID := createEmptyCommit(t, headRepo, headCommitID)
			require.NoError(t, git.PushManaged(t.Context(), headRepo, headRepo, git.PushOptions{
				FromCommit: commitID, ToRefName: git.BranchPrefix + "master", Env: repo_module.PushingEnvironment(headRepo.Owner, headRepo),
			}))
			pull_service.AddTestPullRequestTask(pull_service.TestPullRequestOptions{ // the push runs it in the background, don't wait for that
				RepoID: headRepo.ID, Doer: headRepo.Owner, Branch: "master", IsSync: true, OldCommitID: headCommitID, NewCommitID: commitID,
			})
			syncedCommitID, err := git.GetFullCommitID(t.Context(), baseRepo, pr.GetGitHeadRefName())
			require.NoError(t, err)
			assert.Equal(t, commitID, syncedCommitID)
			return unittest.AssertExistsAndLoadBean(t, &issues_model.Review{IssueID: pr.IssueID, CommitID: approvedCommitID, Type: issues_model.ReviewTypeApprove})
		}
		review := pushEmptyCommit(t)
		assert.False(t, review.Stale || review.Dismissed)

		setPrivate := func(private bool) {
			MakeRequest(t, NewRequestWithJSON(t, "PATCH", "/api/v1/repos/user2/repo1", &api.EditRepoOption{Private: &private}).AddTokenAuth(ownerToken), http.StatusOK)
		}
		setPrivate(true)
		testEditFile(t, ownerSession, "user2", "repo1", "master", "README.md", "not approved\n")
		setPrivate(false)
		review = pushEmptyCommit(t)
		assert.True(t, review.Stale)
		assert.True(t, review.Dismissed)

		// a new head can be merged as soon as the head ref has moved, so its reviews are handled before the queued push task
		reviewedCommitID, err := git.GetFullCommitID(t.Context(), baseRepo, pr.GetGitHeadRefName())
		require.NoError(t, err)
		testSubmitReview(t, reviewerSession, "user4", "repo1", strconv.FormatInt(pr.Index, 10), reviewedCommitID, "approve", http.StatusOK)
		require.NoError(t, git.UpdateRef(t.Context(), headRepo, git.BranchPrefix+"master", approvedCommitID))
		pull_service.UpdatePullsRefs(t.Context(), headRepo.Owner, headRepo, "master", 0)
		headCommitID, err := git.GetFullCommitID(t.Context(), baseRepo, pr.GetGitHeadRefName())
		require.NoError(t, err)
		assert.Equal(t, approvedCommitID, headCommitID)
		review = unittest.AssertExistsAndLoadBean(t, &issues_model.Review{IssueID: pr.IssueID, CommitID: reviewedCommitID, Type: issues_model.ReviewTypeApprove})
		assert.True(t, review.Stale)
		assert.True(t, review.Dismissed)
	})
}
