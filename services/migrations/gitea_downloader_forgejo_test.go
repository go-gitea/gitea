// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"gitea.dev/models/unittest"
	base "gitea.dev/modules/migration"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestForgejoDownloadRepo(t *testing.T) {
	token := os.Getenv("FORGEJO_TEST_TOKEN")

	_, callerFile, _, _ := runtime.Caller(0)
	mockServer := unittest.NewMockWebServer(t, "http://localhost:3000", filepath.Join(filepath.Dir(callerFile), "_mock_data/TestForgejoDownloadRepo"), token != "", unittest.MockServerOptions{
		Routes: func(mux *http.ServeMux) {
			mux.HandleFunc("/api/v1/repos/alice/test_repo/issues/{index}/timeline", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("[]"))
			})
		},
	})

	ctx := t.Context()
	downloader, err := NewGiteaDownloader(ctx, mockServer.URL, "alice/test_repo", "", "", token)
	require.NoError(t, err)
	assert.True(t, downloader.pagination)

	repo, err := downloader.GetRepoInfo(ctx)
	require.NoError(t, err)
	assertRepositoryEqual(t, &base.Repository{
		Name:          "test_repo",
		Owner:         "alice",
		IsPrivate:     true,
		Description:   "Test repository for testing migration from forgejo to gitea",
		Website:       "https://forgejo.example/website",
		CloneURL:      "https://forgejo.example/alice/test_repo.git",
		OriginalURL:   "https://forgejo.example/alice/test_repo",
		DefaultBranch: "main",
	}, repo)

	labels, err := downloader.GetLabels(ctx)
	require.NoError(t, err)
	assertLabelsEqual(t, []*base.Label{
		{Name: "kind/bug", Color: "ee0701", Description: "Something is broken", Exclusive: true},
		{Name: "kind/feature", Color: "0e8a16", Exclusive: true, Archived: true},
		{Name: "question", Color: "cc317c"},
	}, labels)

	releases, err := downloader.GetReleases(ctx)
	require.NoError(t, err)
	require.Len(t, releases, 2)
	assert.Equal(t, "v1.0.0", releases[0].TagName)
	assert.True(t, releases[0].Latest)
	assert.Equal(t, "v0.9.0", releases[1].TagName)
	assert.True(t, releases[1].Prerelease)
	require.Len(t, releases[0].Assets, 2)
	rc, err := releases[0].Assets[0].DownloadFunc()
	require.NoError(t, err)
	content, err := io.ReadAll(rc)
	require.NoError(t, err)
	require.NoError(t, rc.Close())
	assert.Equal(t, "forgejo asset\n", string(content))

	issues, isEnd, err := downloader.GetIssues(ctx, 1, 50)
	require.NoError(t, err)
	assert.True(t, isEnd)
	require.Len(t, issues, 1)
	assert.Equal(t, "first issue", issues[0].Title)
	assert.Equal(t, "v1", issues[0].Milestone)
	assert.Equal(t, []*base.Reaction{{UserID: 1, UserName: "alice", Content: "heart"}, {UserID: 1, UserName: "alice", Content: "+1"}}, issues[0].Reactions)

	comments, _, err := downloader.GetComments(ctx, issues[0])
	require.NoError(t, err)
	require.Len(t, comments, 1)
	assert.Equal(t, "a comment", comments[0].Content)
	assert.Equal(t, []*base.Reaction{{UserID: 1, UserName: "alice", Content: "laugh"}}, comments[0].Reactions)

	prs, _, err := downloader.GetPullRequests(ctx, 1, 50)
	require.NoError(t, err)
	require.Len(t, prs, 3)
	agit, open, merged := prs[0], prs[1], prs[2]
	assert.Equal(t, "refs/pull/4/head", agit.Head.Ref)
	assert.Equal(t, "feature-open", open.Head.Ref)
	assert.True(t, merged.Merged)
	assert.Equal(t, "refs/pull/2/head", merged.Head.Ref)
	assert.Equal(t, "23181c5c8c25740ab7f080faf27cbcae7fd13519", merged.Base.SHA)
	assert.Equal(t, "588ba39bdea707266f2df950dcee1bb5a1764fed", merged.MergeCommitSHA)

	comments, _, err = downloader.GetComments(ctx, agit)
	require.NoError(t, err)
	assert.Empty(t, comments)

	reviews, err := downloader.GetReviews(ctx, open)
	require.NoError(t, err)
	require.Len(t, reviews, 2)
	assert.Equal(t, base.ReviewStateChangesRequested, reviews[0].State)
	assert.True(t, reviews[0].Dismissed)
	require.Len(t, reviews[0].Comments, 1)
	assert.Equal(t, "fix this", reviews[0].Comments[0].Content)
	assert.Equal(t, 1, reviews[0].Comments[0].Line)
	assert.Equal(t, "bob", reviews[0].Comments[0].PosterName)
	assert.Equal(t, base.ReviewStateCommented, reviews[1].State)
	assert.False(t, reviews[1].Dismissed)
}

func TestGiteaDownloaderServerVersion(t *testing.T) {
	for rawVersion, pagination := range map[string]bool{
		"1.11.0":              false,
		"1.12.0-rc1":          true,
		"11.0.0+gitea-1.11.0": false,
		"development":         false,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/version" {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprintf(w, `{"version":%q}`, rawVersion)
		}))
		downloader, err := NewGiteaDownloader(t.Context(), server.URL, "owner/repo", "", "", "")
		server.Close()
		require.NoError(t, err)
		assert.Equal(t, pagination, downloader.pagination, rawVersion)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer server.Close()
	_, err := NewGiteaDownloader(t.Context(), server.URL, "owner/repo", "", "", "bad-token")
	assert.Error(t, err)
}

func TestGiteaDownloaderDisabledUnits(t *testing.T) {
	for _, testCase := range []struct {
		unitsEnabled      bool
		externalTracker   string
		pullsEnabled      bool
		wantIssuesOrPulls bool
	}{
		{false, "null", false, false},
		{false, "null", true, true},
		{true, "null", false, true},
		{true, "{}", false, false},
		{true, "{}", true, true},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/version":
				_, _ = w.Write([]byte(`{"version":"1.27.0"}`))
			case "/api/v1/repos/owner/repo":
				_, _ = fmt.Fprintf(w, `{"has_issues":%t,"has_pull_requests":%t,"has_releases":%t,"external_tracker":%s}`,
					testCase.unitsEnabled, testCase.pullsEnabled, testCase.unitsEnabled, testCase.externalTracker)
			case "/api/v1/repos/owner/repo/releases":
				http.Error(w, "forbidden", http.StatusForbidden)
			default:
				http.NotFound(w, r)
			}
		}))

		ctx := t.Context()
		downloader, err := NewGiteaDownloader(ctx, server.URL, "owner/repo", "", "", "")
		require.NoError(t, err)
		_, issuesEnd, issuesErr := downloader.GetIssues(ctx, 1, 10)
		_, prsEnd, prsErr := downloader.GetPullRequests(ctx, 1, 10)
		_, releasesErr := downloader.GetReleases(ctx)
		_, milestonesErr := downloader.GetMilestones(ctx)
		_, labelsErr := downloader.GetLabels(ctx)
		server.Close()

		assert.Equal(t, testCase.unitsEnabled && testCase.externalTracker == "null", issuesErr != nil)
		assert.Equal(t, testCase.pullsEnabled, prsErr != nil)
		assert.Equal(t, testCase.unitsEnabled, releasesErr != nil)
		assert.Equal(t, testCase.wantIssuesOrPulls, milestonesErr != nil)
		assert.Equal(t, testCase.wantIssuesOrPulls, labelsErr != nil)
		assert.Equal(t, !testCase.unitsEnabled || testCase.externalTracker != "null", issuesEnd)
		assert.Equal(t, !testCase.pullsEnabled, prsEnd)
	}
}
