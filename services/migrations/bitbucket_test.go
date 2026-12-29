// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gitea.dev/models/unittest"
	base "gitea.dev/modules/migration"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBitbucketDownloadRepo(t *testing.T) {
	token := os.Getenv("BITBUCKET_READ_TOKEN")
	mockServer := unittest.NewMockWebServer(t, "https://api.bitbucket.org", "_mock_data/TestBitbucketDownloadRepo", token != "", unittest.MockServerOptions{
		FixtureName: func(r *http.Request, _ []byte) string { return "GET_" + url.QueryEscape(r.URL.Path) },
	})
	ctx := t.Context()

	downloader := NewBitbucketDownloader(mockServer.URL+"/2.0", "gitea", "test_repo", token)
	repo, err := downloader.GetRepoInfo(ctx)
	require.NoError(t, err)
	assertRepositoryEqual(t, &base.Repository{
		Name:          "test_repo",
		Owner:         "gitea",
		CloneURL:      "https://bitbucket.org/gitea/test_repo.git",
		OriginalURL:   "https://bitbucket.org/gitea/test_repo",
		DefaultBranch: "master",
	}, repo)

	prs, isEnd, err := downloader.GetPullRequests(ctx, 1, 10)
	require.NoError(t, err)
	assert.True(t, isEnd)
	assertPullRequestsEqual(t, []*base.PullRequest{{
		Number:     1,
		PosterID:   5793964208530042003,
		PosterName: "Lunny Xiao",
		Title:      "Update LICENSE",
		Content:    "do not merge this PR",
		State:      "open",
		Created:    time.Date(2026, 10, 7, 18, 39, 55, 551762000, time.UTC),
		Updated:    time.Date(2026, 10, 7, 18, 40, 40, 122213000, time.UTC),
		Head: base.PullRequestBranch{
			CloneURL:  "https://bitbucket.org/gitea/test_repo.git",
			Ref:       "feat/test",
			SHA:       "9f733b96b98a4175276edf6a2e1231489c3bdd23",
			OwnerName: "gitea",
			RepoName:  "test_repo",
		},
		Base: base.PullRequestBranch{
			Ref:       "master",
			SHA:       "c59c9b451acca9d106cc19d61d87afe3fbbb8b83",
			OwnerName: "gitea",
			RepoName:  "test_repo",
		},
	}}, prs)

	downloader = NewBitbucketDownloader(mockServer.URL+"/2.0", "atlassian", "aui", token)
	prs, isEnd, err = downloader.GetPullRequests(ctx, 1, 1)
	require.NoError(t, err)
	assert.False(t, isEnd)
	require.Len(t, prs, 1)
	assert.Equal(t, "closed", prs[0].State)
	assert.True(t, prs[0].Merged)
	assert.NotNil(t, prs[0].MergedTime)
	assert.Len(t, prs[0].MergeCommitSHA, 40)
	assert.Empty(t, prs[0].Head.SHA)
	assert.Len(t, prs[0].Base.SHA, 40)

	comments, isEnd, err := downloader.GetComments(ctx, prs[0])
	require.NoError(t, err)
	assert.True(t, isEnd)
	assert.Len(t, comments, 25)
}

func TestBitbucketDownloader(t *testing.T) {
	headSHA := strings.Repeat("a", 40)
	const reviewedSHA = "991e75b388f1"
	var commentRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/2.0/repositories/w/r/pullrequests":
			_, _ = w.Write([]byte(`{"values":[{"id":3,"state":"OPEN","draft":true,"comment_count":6,"updated_on":"2024-01-03T00:00:00Z","source":{"commit":{"hash":"` + headSHA + `"},"repository":{"full_name":"w/r"}},"participants":[
				{"user":{"nickname":"alice"},"approved":true,"participated_on":"2024-01-02T00:00:00Z"},
				{"user":{"nickname":"bob"},"state":"changes_requested"},
				{"user":{"nickname":"carol"}}]}]}`))
		case "/2.0/repositories/w/r/pullrequests/3/comments":
			commentRequests.Add(1)
			_, _ = w.Write([]byte(`{"values":[
				{"id":1,"content":{"raw":"general"},"user":{"nickname":"alice"}},
				{"id":2,"content":{"raw":"range"},"user":{"nickname":"bob"},"inline":{"path":"a.txt","start_to":3,"to":5},"resolution":{}},
				{"id":3,"content":{"raw":"earlier commit"},"user":{"nickname":"bob"},"inline":{"path":"a.txt","start_from":5,"from":7,"context_lines":"--- a/a.txt\n+++ b/a.txt\n@@ -5,4 +5,2 @@\n five\n-six\n-seven\n eight\n"},"links":{"code":{"href":"https://api.bitbucket.org/2.0/repositories/w/r/diff/w/r:` + reviewedSHA + `..d3d92ee74d85?path=a.txt"}}},
				{"id":4,"content":{"raw":"gone"},"user":{"nickname":"bob"},"deleted":true},
				{"id":5,"content":{"raw":"file"},"user":{"nickname":"bob"},"inline":{"path":"b.txt"}},
				{"id":6,"content":{"raw":"reply"},"user":{"nickname":"carol"},"created_on":"2024-01-01T00:00:00Z","parent":{"id":3}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	downloader := NewBitbucketDownloader(server.URL+"/2.0", "w", "r", "tok")
	prs, _, err := downloader.GetPullRequests(t.Context(), 1, 10)
	require.NoError(t, err)
	require.Len(t, prs, 1)
	assert.True(t, prs[0].IsDraft)

	comments, _, err := downloader.GetComments(t.Context(), prs[0])
	require.NoError(t, err)
	require.Len(t, comments, 1)
	assert.Equal(t, "general", comments[0].Content)

	reviews, err := downloader.GetReviews(t.Context(), prs[0])
	require.NoError(t, err)
	assert.EqualValues(t, 1, commentRequests.Load())
	bobID := bitbucketUserID(bitbucketUser{Nickname: "bob"})
	assertReviewsEqual(t, []*base.Review{
		newCommentReview(3, &base.ReviewComment{ID: 2, Content: "range", TreePath: "a.txt", OriginalStartLine: 3, OriginalLine: 5, PosterID: bobID, PosterName: "bob", Resolved: true}),
		newCommentReview(3, &base.ReviewComment{
			ID: 3, Content: "earlier commit", TreePath: "a.txt", OriginalStartLine: -5, OriginalLine: -7,
			DiffHunk: "@@ -5,4 +5,2 @@\n five\n-six\n-seven\n eight\n", CommitID: reviewedSHA, PosterID: bobID, PosterName: "bob",
		}),
		newCommentReview(3, &base.ReviewComment{ID: 5, Content: "file", TreePath: "b.txt", PosterID: bobID, PosterName: "bob"}),
		newCommentReview(3, &base.ReviewComment{
			ID: 6, InReplyTo: 3, Content: "reply", TreePath: "a.txt", OriginalStartLine: -5, OriginalLine: -7, DiffHunk: "@@ -5,4 +5,2 @@\n five\n-six\n-seven\n eight\n", PosterID: bitbucketUserID(bitbucketUser{Nickname: "carol"}),
			PosterName: "carol", CreatedAt: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
		}),
		{IssueIndex: 3, ReviewerID: bitbucketUserID(bitbucketUser{Nickname: "alice"}), ReviewerName: "alice", State: base.ReviewStateApproved, CreatedAt: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)},
		{IssueIndex: 3, ReviewerID: bobID, ReviewerName: "bob", State: base.ReviewStateChangesRequested, CreatedAt: time.Date(2024, 1, 3, 0, 0, 0, 0, time.UTC)},
	}, reviews)

	cloneURL, err := downloader.FormatCloneURL(base.MigrateOptions{AuthUsername: "me@example.com", AuthPassword: "tok"}, "https://bitbucket.org/w/r")
	require.NoError(t, err)
	assert.Equal(t, "https://x-token-auth:tok@bitbucket.org/w/r", cloneURL)

	_, err = (&BitbucketDownloaderFactory{}).New(t.Context(), base.MigrateOptions{CloneAddr: "https://git.example.com/w/r.git"})
	assert.ErrorContains(t, err, "invalid Bitbucket Cloud URL")
}

func TestBitbucketPullRequestClosedTime(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"values":[{"id":1,"state":"MERGED","created_on":"2024-01-01T00:00:00Z","updated_on":"2024-02-01T00:00:00Z","closed_on":"2024-01-05T00:00:00Z"},
			{"id":2,"state":"DECLINED","created_on":"2024-01-01T00:00:00Z","updated_on":"2024-02-01T00:00:00Z"}]}`))
	}))
	defer server.Close()

	prs, _, err := NewBitbucketDownloader(server.URL+"/2.0", "w", "r", "").GetPullRequests(t.Context(), 1, 10)
	require.NoError(t, err)
	require.Len(t, prs, 2)
	assert.Equal(t, time.Date(2024, 1, 5, 0, 0, 0, 0, time.UTC), *prs[0].MergedTime)
	assert.Equal(t, *prs[0].MergedTime, *prs[0].Closed)
	assert.Equal(t, time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC), *prs[1].Closed) // falls back to updated_on
}
