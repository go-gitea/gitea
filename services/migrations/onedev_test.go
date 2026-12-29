// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"gitea.dev/models/unittest"
	base "gitea.dev/modules/migration"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOneDevServerVersion(t *testing.T) {
	type respMapType map[string]struct {
		code int
		body string
	}
	var respMap atomic.Pointer[respMapType]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, ok := (*respMap.Load())[r.URL.Path]
		w.WriteHeader(util.Iif(ok, resp.code, http.StatusNotFound))
		_, _ = io.WriteString(w, resp.body)
	}))
	defer server.Close()

	baseURL, err := url.Parse(server.URL)
	assert.NoError(t, err)
	downloader := func() *OneDevDownloader { return &OneDevDownloader{baseURL: baseURL, client: server.Client()} }

	t.Run("LegacyEndpoint", func(t *testing.T) {
		respMap.Store(&respMapType{"/~api/version/server": {code: http.StatusOK, body: "12.0.1"}})
		d := downloader()
		v, err := d.getServerVersion(t.Context())
		assert.NoError(t, err)
		assert.Equal(t, "12.0.1", v.String())
		respMap.Store(&respMapType{}) // remove the legacy endpoint, next call should still succeed by using cached version
		v, err = d.getServerVersion(t.Context())
		assert.NoError(t, err)
		assert.Equal(t, "12.0.1", v.String())
	})

	t.Run("NewEndpoint", func(t *testing.T) {
		respMap.Store(&respMapType{"/~api/server/version": {code: http.StatusOK, body: "16.9.7"}})
		v, err := downloader().getServerVersion(t.Context())
		assert.NoError(t, err)
		assert.Equal(t, "16.9.7", v.String())
	})

	t.Run("NoEndpoint", func(t *testing.T) {
		respMap.Store(&respMapType{})
		_, err := downloader().getServerVersion(t.Context())
		assert.ErrorContains(t, err, "server version request failed")
	})
}

func TestOneDevChangeComments(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, util.Iif(r.URL.Path == "/~api/issues/1/changes", `[
			{"data": {"content": "from content", "comment": "ignored"}},
			{"data": {"other": 1, "comment": "from comment"}},
			{"data": {"content": {"a": 1}, "comment": "ignored"}},
			{"data": {"content": null, "comment": "ignored"}}
		]`, "[]"))
	}))
	defer server.Close()
	baseURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	comments, _, err := NewOneDevDownloader(t.Context(), baseURL, "", "", "repo").GetComments(t.Context(), &base.Issue{ForeignIndex: 1, Context: onedevIssueContext{}})
	require.NoError(t, err)
	require.Len(t, comments, 2)
	assert.Equal(t, "from content", comments[0].Content)
	assert.Equal(t, "from comment", comments[1].Content)
}

func TestOneDevDownloadRepo(t *testing.T) {
	liveMode := os.Getenv("ONEDEV_LIVE") != ""

	_, callerFile, _, _ := runtime.Caller(0)
	fixtureDir := filepath.Join(filepath.Dir(callerFile), "_mock_data/TestOneDevDownloadRepo")
	mockServer := unittest.NewMockWebServer(t, "https://code.onedev.io", fixtureDir, liveMode)

	u, _ := url.Parse(mockServer.URL)
	ctx := t.Context()
	downloader := NewOneDevDownloader(ctx, u, "", "", "go-gitea-test_repo")
	repo, err := downloader.GetRepoInfo(ctx)
	assert.NoError(t, err)
	assertRepositoryEqual(t, &base.Repository{
		Name:        "go-gitea-test_repo",
		Owner:       "",
		Description: "Test repository for testing migration from OneDev to gitea",
		CloneURL:    mockServer.URL + "/go-gitea-test_repo",
		OriginalURL: mockServer.URL + "/go-gitea-test_repo",
	}, repo)

	milestones, err := downloader.GetMilestones(ctx)
	assert.NoError(t, err)
	deadline := time.Unix(1620086400, 0)
	assertMilestonesEqual(t, []*base.Milestone{
		{
			Title:    "1.0.0",
			Deadline: &deadline,
			Closed:   &deadline,
			State:    "closed",
		},
		{
			Title:       "1.1.0",
			Description: "next things?",
			State:       "open",
		},
	}, milestones)

	labels, err := downloader.GetLabels(ctx)
	assert.NoError(t, err)
	assert.Len(t, labels, 6)

	issues, isEnd, err := downloader.GetIssues(ctx, 1, 2)
	assert.NoError(t, err)
	assert.False(t, isEnd)
	assertIssuesEqual(t, []*base.Issue{
		{
			Number:     4,
			Title:      "Hi there",
			Content:    "an issue not assigned to a milestone",
			PosterName: "User 336",
			State:      "open",
			Created:    time.Unix(1628549776, 734000000),
			Updated:    time.Unix(1628549776, 734000000),
			Labels: []*base.Label{
				{
					Name: "Improvement",
				},
			},
			ForeignIndex: 398,
			Context:      onedevIssueContext{IsPullRequest: false},
		},
		{
			Number:     3,
			Title:      "Add an awesome feature",
			Content:    "just another issue to test against",
			PosterName: "User 336",
			State:      "open",
			Milestone:  "1.1.0",
			Created:    time.Unix(1628549749, 878000000),
			Updated:    time.Unix(1628549749, 878000000),
			Labels: []*base.Label{
				{
					Name: "New Feature",
				},
			},
			ForeignIndex: 397,
			Context:      onedevIssueContext{IsPullRequest: false},
		},
	}, issues)

	comments, _, err := downloader.GetComments(ctx, &base.Issue{
		Number:       4,
		ForeignIndex: 398,
		Context:      onedevIssueContext{IsPullRequest: false},
	})
	assert.NoError(t, err)
	assertCommentsEqual(t, []*base.Comment{
		{
			IssueIndex: 4,
			PosterID:   336,
			PosterName: "User 336",
			Created:    time.Unix(1628549791, 128000000),
			Updated:    time.Unix(1628549791, 128000000),
			Content:    "it has a comment\n\nEDIT: that got edited",
		},
	}, comments)

	prs, _, err := downloader.GetPullRequests(ctx, 1, 1)
	require.NoError(t, err)
	require.Len(t, prs, 1)
	assertPullRequestsEqual(t, []*base.PullRequest{
		{
			Number:     5,
			Title:      "Pull to add a new file",
			Content:    "just do some git stuff",
			PosterID:   336,
			PosterName: "User 336",
			State:      "open",
			Created:    time.Unix(1628550076, 25000000),
			Updated:    time.Unix(1628550076, 25000000),
			Head: base.PullRequestBranch{
				Ref:      "branch-for-a-pull",
				SHA:      "343deffe3526b9bc84e873743ff7f6e6d8b827c0",
				RepoName: "go-gitea-test_repo",
			},
			Base: base.PullRequestBranch{
				Ref:      "master",
				SHA:      "f32b0a9dfd09a60f616f29158f772cedd89942d2",
				RepoName: "go-gitea-test_repo",
			},
			ForeignIndex: 186,
			Context:      onedevIssueContext{IsPullRequest: true},
		},
	}, prs)

	rvs, err := downloader.GetReviews(ctx, prs[0])
	require.NoError(t, err)
	commentDate := time.Date(2021, time.August, 10, 0, 0, 0, 0, time.UTC)
	replyDate := commentDate.Add(time.Minute)
	assertReviewsEqual(t, []*base.Review{
		{
			IssueIndex:   5,
			ReviewerID:   317,
			ReviewerName: "User 317",
			State:        "PENDING",
		},
		newCommentReview(5, &base.ReviewComment{
			ID:                1,
			Content:           "Keep these lines",
			TreePath:          "README.md",
			OriginalStartLine: -1,
			OriginalLine:      -3,
			CommitID:          "343deffe3526b9bc84e873743ff7f6e6d8b827c0",
			PosterID:          317,
			PosterName:        "User 317",
			Resolved:          true,
			CreatedAt:         commentDate,
			UpdatedAt:         commentDate,
		}),
		newCommentReview(5, &base.ReviewComment{
			InReplyTo:  1,
			Content:    "Restored",
			PosterID:   336,
			PosterName: "User 336",
			CreatedAt:  replyDate,
			UpdatedAt:  replyDate,
		}),
		newCommentReview(5, &base.ReviewComment{
			ID:                2,
			Content:           "Clarify this",
			TreePath:          "new.txt",
			OriginalStartLine: 5,
			OriginalLine:      5,
			CommitID:          "0123456789abcdef0123456789abcdef01234567",
			PosterID:          317,
			PosterName:        "User 317",
			CreatedAt:         commentDate,
			UpdatedAt:         commentDate,
		}),
	}, rvs)
}

func TestOneDevLegacyReviews(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/~api/pulls/186/reviews" {
			_, _ = io.WriteString(w, `[{"userId":317,"status":"APPROVED"}]`)
		} else {
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	baseURL, err := url.Parse(server.URL)
	require.NoError(t, err)
	downloader := NewOneDevDownloader(t.Context(), baseURL, "", "", "repo")
	downloader.userMap[317] = &onedevUser{ID: 317, Name: "reviewer"}
	reviews, err := downloader.GetReviews(t.Context(), &base.PullRequest{Number: 5, ForeignIndex: 186})
	require.NoError(t, err)
	assertReviewsEqual(t, []*base.Review{{
		IssueIndex:   5,
		ReviewerID:   317,
		ReviewerName: "reviewer",
		State:        base.ReviewStateApproved,
	}}, reviews)
}
