// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	pull_service "gitea.dev/services/pull"
	repo_service "gitea.dev/services/repository"
	files_service "gitea.dev/services/repository/files"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPullResolveConflicts(t *testing.T) {
	onGiteaRun(t, func(t *testing.T, _ *url.URL) {
		if !git.DefaultFeatures().SupportGitMergeTree {
			t.Skip("git merge-tree is required")
		}
		user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		org26 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 26})

		commit := func(repo *repo_model.Repository, oldBranch, newBranch, op, path, content string) {
			t.Helper()
			sig := &files_service.IdentityOptions{GitUserName: user2.Name, GitUserEmail: user2.Email}
			_, err := files_service.ChangeRepoFiles(t.Context(), repo, user2, &files_service.ChangeRepoFilesOptions{
				Files:     []*files_service.ChangeRepoFile{{Operation: op, TreePath: path, ContentReader: strings.NewReader(content)}},
				Message:   op + " " + path,
				OldBranch: oldBranch,
				NewBranch: newBranch,
				Author:    sig,
				Committer: sig,
				Dates:     &files_service.CommitDateOptions{Author: time.Now(), Committer: time.Now()},
			})
			require.NoError(t, err)
		}

		// the head repo is a fork, the "base" and "head" branches modify "conflict.txt" differently
		baseRepo, err := repo_service.CreateRepository(t.Context(), user2, user2, repo_service.CreateRepoOptions{Name: "repo-pr-conflicts", AutoInit: true, Readme: "Default"})
		require.NoError(t, err)
		commit(baseRepo, "master", "master", "create", "conflict.txt", "ancestor\n")
		headRepo, err := repo_service.ForkRepository(t.Context(), user2, org26, repo_service.ForkRepoOptions{BaseRepo: baseRepo, Name: "repo-pr-conflicts"})
		require.NoError(t, err)
		commit(baseRepo, "master", "master", "update", "conflict.txt", "base version\n")
		commit(baseRepo, "master", "master", "create", "other.txt", "from base\n")
		commit(headRepo, "master", "feature", "update", "conflict.txt", "head version\n")

		pullIssue := &issues_model.Issue{RepoID: baseRepo.ID, Title: "pull with conflicts", PosterID: user2.ID, Poster: user2, IsPull: true}
		pullRequest := &issues_model.PullRequest{
			HeadRepoID: headRepo.ID, BaseRepoID: baseRepo.ID, HeadBranch: "feature", BaseBranch: "master",
			HeadRepo: headRepo, BaseRepo: baseRepo, Type: issues_model.PullRequestGitea,
		}
		basePerm, err := access_model.GetDoerRepoPermission(t.Context(), baseRepo, user2)
		require.NoError(t, err)
		require.NoError(t, pull_service.NewPullRequest(t.Context(), basePerm, &pull_service.NewPullRequestOptions{Repo: baseRepo, Issue: pullIssue, PullRequest: pullRequest}))
		pullLink := "/" + baseRepo.FullName() + "/pulls/" + "1"
		require.Equal(t, int64(1), pullIssue.Index)

		waitForPullStatus := func(status issues_model.PullRequestStatus) {
			t.Helper()
			require.Eventually(t, func() bool {
				return unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: pullRequest.ID}).Status == status
			}, 10*time.Second, 100*time.Millisecond)
		}
		waitForPullStatus(issues_model.PullRequestStatusConflict)

		session := loginUser(t, user2.Name)
		resp := session.MakeRequest(t, NewRequest(t, "GET", pullLink), http.StatusOK)
		assert.Equal(t, pullLink+"/conflicts", NewHTMLParser(t, resp.Body).Find(`.pull-merge-box a[href$="/conflicts"]`).AttrOr("href", ""))

		resp = session.MakeRequest(t, NewRequest(t, "GET", pullLink+"/conflicts"), http.StatusOK)
		editor := NewHTMLParser(t, resp.Body).Find(".conflict-editor")
		require.Equal(t, 1, editor.Length())
		assert.Equal(t, "conflict.txt", editor.Find(".conflict-file-item").AttrOr("data-path", ""))
		headCommitID, baseCommitID := editor.AttrOr("data-head-commit-id", ""), editor.AttrOr("data-base-commit-id", "")

		resp = session.MakeRequest(t, NewRequest(t, "GET", pullLink+"/conflicts/file?path=conflict.txt"), http.StatusOK)
		assert.Equal(t, "<<<<<<< feature\nhead version\n=======\nbase version\n>>>>>>> master\n", DecodeJSON(t, resp, map[string]string{})["content"])
		session.MakeRequest(t, NewRequest(t, "GET", pullLink+"/conflicts/file?path=other.txt"), http.StatusNotFound)

		type file struct{ Path, Content string }
		postResolution := func(headID string, files []file, expectedStatus int) {
			t.Helper()
			jsonFiles := make([]map[string]string, 0, len(files))
			for _, f := range files {
				jsonFiles = append(jsonFiles, map[string]string{"path": f.Path, "content": f.Content})
			}
			req := NewRequestWithJSON(t, "POST", pullLink+"/conflicts", map[string]any{"head_commit_id": headID, "base_commit_id": baseCommitID, "files": jsonFiles})
			session.MakeRequest(t, req, expectedStatus)
		}
		postResolution(headCommitID, []file{{"conflict.txt", "<<<<<<< feature\n"}}, http.StatusBadRequest)
		postResolution(headCommitID, []file{{"conflict.txt", "resolved\n"}, {"other.txt", "changed\n"}}, http.StatusBadRequest)
		postResolution(baseCommitID, []file{{"conflict.txt", "resolved\n"}}, http.StatusBadRequest) // outdated
		postResolution(headCommitID, []file{{"conflict.txt", "resolved\n"}}, http.StatusOK)

		run := func(cmd *gitcmd.Command) string {
			stdout, _, err := cmd.WithRepo(headRepo).RunStdString(t.Context())
			require.NoError(t, err)
			return strings.TrimSpace(stdout)
		}
		assert.Equal(t, headCommitID+" "+baseCommitID, run(gitcmd.NewCommand("log", "-1", "--pretty=%P", "refs/heads/feature")))
		assert.Equal(t, "resolved", run(gitcmd.NewCommand("show", "refs/heads/feature:conflict.txt")))
		assert.Equal(t, "from base", run(gitcmd.NewCommand("show", "refs/heads/feature:other.txt")))
		waitForPullStatus(issues_model.PullRequestStatusMergeable)

		// no conflicts anymore
		session.MakeRequest(t, NewRequest(t, "GET", pullLink+"/conflicts"), http.StatusNotFound)
	})
}
