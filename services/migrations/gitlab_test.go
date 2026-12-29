// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"gitea.dev/models/unittest"
	"gitea.dev/modules/json"
	base "gitea.dev/modules/migration"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gitlab "gitlab.com/gitlab-org/api/client-go/v3"
)

func TestGitlabDownloadRepo(t *testing.T) {
	token := os.Getenv("GITLAB_READ_TOKEN")
	liveMode := token != ""

	_, callerFile, _, _ := runtime.Caller(0)
	fixtureDir := filepath.Join(filepath.Dir(callerFile), "_mock_data/TestGitlabDownloadRepo")
	mockServer := unittest.NewMockWebServer(t, "https://gitlab.com", fixtureDir, liveMode)

	ctx := t.Context()
	downloader, err := NewGitlabDownloader(ctx, mockServer.URL, "gitea/test_repo", token)
	if err != nil {
		t.Fatalf("NewGitlabDownloader is nil: %v", err)
	}
	repo, err := downloader.GetRepoInfo(ctx)
	assert.NoError(t, err)
	// Repo Owner is blank in Gitlab Group repos
	assertRepositoryEqual(t, &base.Repository{
		Name:          "test_repo",
		Owner:         "",
		Description:   "Test repository for testing migration from gitlab to gitea",
		CloneURL:      mockServer.URL + "/gitea/test_repo.git",
		OriginalURL:   mockServer.URL + "/gitea/test_repo",
		DefaultBranch: "master",
	}, repo)

	topics, err := downloader.GetTopics(ctx)
	assert.NoError(t, err)
	assert.Len(t, topics, 2)
	assert.Equal(t, []string{"migration", "test"}, topics)

	milestones, err := downloader.GetMilestones(ctx)
	assert.NoError(t, err)
	assertMilestonesEqual(t, []*base.Milestone{
		{
			Title:   "1.1.0",
			Created: time.Date(2019, 11, 28, 8, 42, 44, 575000000, time.UTC),
			Updated: new(time.Date(2019, 11, 28, 8, 42, 44, 575000000, time.UTC)),
			State:   "active",
		},
		{
			Title:   "1.0.0",
			Created: time.Date(2019, 11, 28, 8, 42, 30, 301000000, time.UTC),
			Updated: new(time.Date(2019, 11, 28, 15, 57, 52, 401000000, time.UTC)),
			Closed:  new(time.Date(2019, 11, 28, 15, 57, 52, 401000000, time.UTC)),
			State:   "closed",
		},
	}, milestones)

	labels, err := downloader.GetLabels(ctx)
	assert.NoError(t, err)
	assertLabelsEqual(t, []*base.Label{
		{
			Name:  "bug",
			Color: "d9534f",
		},
		{
			Name:  "confirmed",
			Color: "d9534f",
		},
		{
			Name:  "critical",
			Color: "d9534f",
		},
		{
			Name:  "discussion",
			Color: "428bca",
		},
		{
			Name:  "documentation",
			Color: "f0ad4e",
		},
		{
			Name:  "duplicate",
			Color: "7f8c8d",
		},
		{
			Name:  "enhancement",
			Color: "5cb85c",
		},
		{
			Name:  "suggestion",
			Color: "428bca",
		},
		{
			Name:  "support",
			Color: "f0ad4e",
		},
	}, labels)

	releases, err := downloader.GetReleases(ctx)
	assert.NoError(t, err)
	assertReleasesEqual(t, []*base.Release{
		{
			TagName:         "v0.9.99",
			TargetCommitish: "0720a3ec57c1f843568298117b874319e7deee75",
			Name:            "First Release",
			Body:            "A test release",
			Created:         time.Date(2019, 11, 28, 9, 9, 48, 840000000, time.UTC),
			PublisherID:     1241334,
			PublisherName:   "lafriks",
		},
	}, releases)

	issues, isEnd, err := downloader.GetIssues(ctx, 1, 2)
	assert.NoError(t, err)
	assert.False(t, isEnd)

	assertIssuesEqual(t, []*base.Issue{
		{
			Number:     1,
			Title:      "Please add an animated gif icon to the merge button",
			Content:    "I just want the merge button to hurt my eyes a little. :stuck_out_tongue_closed_eyes:",
			Milestone:  "1.0.0",
			PosterID:   1241334,
			PosterName: "lafriks",
			State:      "closed",
			Created:    time.Date(2019, 11, 28, 8, 43, 35, 459000000, time.UTC),
			Updated:    time.Date(2019, 11, 28, 8, 46, 23, 304000000, time.UTC),
			Labels: []*base.Label{
				{
					Name: "bug",
				},
				{
					Name: "discussion",
				},
			},
			Reactions: []*base.Reaction{
				{
					UserID:   1241334,
					UserName: "lafriks",
					Content:  "thumbsup",
				},
				{
					UserID:   1241334,
					UserName: "lafriks",
					Content:  "open_mouth",
				},
			},
			Closed: new(time.Date(2019, 11, 28, 8, 46, 23, 275000000, time.UTC)),
		},
		{
			Number:     2,
			Title:      "Test issue",
			Content:    "This is test issue 2, do not touch!",
			Milestone:  "1.1.0",
			PosterID:   1241334,
			PosterName: "lafriks",
			State:      "closed",
			Created:    time.Date(2019, 11, 28, 8, 44, 46, 277000000, time.UTC),
			Updated:    time.Date(2019, 11, 28, 8, 45, 44, 987000000, time.UTC),
			Labels: []*base.Label{
				{
					Name: "duplicate",
				},
			},
			Reactions: []*base.Reaction{
				{
					UserID:   1241334,
					UserName: "lafriks",
					Content:  "thumbsup",
				},
				{
					UserID:   1241334,
					UserName: "lafriks",
					Content:  "thumbsdown",
				},
				{
					UserID:   1241334,
					UserName: "lafriks",
					Content:  "laughing",
				},
				{
					UserID:   1241334,
					UserName: "lafriks",
					Content:  "tada",
				},
				{
					UserID:   1241334,
					UserName: "lafriks",
					Content:  "confused",
				},
				{
					UserID:   1241334,
					UserName: "lafriks",
					Content:  "hearts",
				},
			},
			Closed: new(time.Date(2019, 11, 28, 8, 45, 44, 959000000, time.UTC)),
		},
	}, issues)

	comments, _, err := downloader.GetComments(ctx, &base.Issue{
		Number:       2,
		ForeignIndex: 2,
		Context:      &gitlabIssueContext{},
	})
	assert.NoError(t, err)
	assertCommentsEqual(t, []*base.Comment{
		{
			IssueIndex: 2,
			PosterID:   1241334,
			PosterName: "lafriks",
			Created:    time.Date(2019, 11, 28, 8, 44, 52, 501000000, time.UTC),
			Content:    "This is a comment",
			Reactions:  nil,
		},
		{
			IssueIndex: 2,
			PosterID:   1241334,
			PosterName: "lafriks",
			Created:    time.Date(2019, 11, 28, 8, 45, 2, 329000000, time.UTC),
			Content:    "changed milestone to %2",
			Reactions:  nil,
		},
		{
			IssueIndex: 2,
			PosterID:   1241334,
			PosterName: "lafriks",
			Created:    time.Date(2019, 11, 28, 8, 45, 45, 7000000, time.UTC),
			Content:    "closed",
			Reactions:  nil,
		},
		{
			IssueIndex: 2,
			PosterID:   1241334,
			PosterName: "lafriks",
			Created:    time.Date(2019, 11, 28, 8, 45, 53, 501000000, time.UTC),
			Content:    "A second comment",
			Reactions:  nil,
		},
	}, comments)

	prs, _, err := downloader.GetPullRequests(ctx, 1, 2)
	assert.NoError(t, err)
	assertPullRequestsEqual(t, []*base.PullRequest{
		{
			Number:     6,
			Title:      "Test/parsing",
			Content:    "This MR was created in error, feel free to delete when convenient. Sorry for the noise.",
			Milestone:  "",
			PosterID:   10529876,
			PosterName: "patdyn",
			State:      "closed",
			Created:    time.Date(2025, 11, 25, 9, 21, 42, 628000000, time.UTC),
			Labels:     []*base.Label{},
			Reactions:  []*base.Reaction{},
			PatchURL:   mockServer.URL + "/gitea/test_repo/-/merge_requests/4.patch",
			Head: base.PullRequestBranch{
				Ref:       "test/parsing",
				CloneURL:  mockServer.URL + "/gitea/test_repo/-/merge_requests/4",
				SHA:       "c59c9b451acca9d106cc19d61d87afe3fbbb8b83",
				RepoName:  "test_repo",
				OwnerName: "patdyn",
			},
			Base: base.PullRequestBranch{
				Ref:       "master",
				SHA:       "c59c9b451acca9d106cc19d61d87afe3fbbb8b83",
				OwnerName: "patdyn",
				RepoName:  "test_repo",
			},
			Closed:         new(time.Date(2025, 11, 25, 9, 43, 14, 581000000, time.UTC)),
			Merged:         false,
			MergedTime:     nil,
			MergeCommitSHA: "",
			ForeignIndex:   4,
		},
		{
			Number:     5,
			Title:      "Test branch",
			Content:    "do not merge this PR",
			Milestone:  "",
			PosterID:   2005797,
			PosterName: "oliverpool",
			State:      "closed",
			Created:    time.Date(2024, 9, 3, 7, 52, 8, 78000000, time.UTC),
			Labels:     []*base.Label{},
			Reactions: []*base.Reaction{{
				UserID:   2005797,
				UserName: "oliverpool",
				Content:  "thumbsup",
			}},
			PatchURL: mockServer.URL + "/gitea/test_repo/-/merge_requests/3.patch",
			Head: base.PullRequestBranch{
				Ref:       "feat/test",
				CloneURL:  mockServer.URL + "/gitea/test_repo/-/merge_requests/3",
				SHA:       "9f733b96b98a4175276edf6a2e1231489c3bdd23",
				RepoName:  "test_repo",
				OwnerName: "oliverpool",
			},
			Base: base.PullRequestBranch{
				Ref:       "master",
				SHA:       "c59c9b451acca9d106cc19d61d87afe3fbbb8b83",
				OwnerName: "oliverpool",
				RepoName:  "test_repo",
			},
			Closed:         new(time.Date(2024, 9, 3, 7, 52, 28, 488000000, time.UTC)),
			Merged:         false,
			MergedTime:     nil,
			MergeCommitSHA: "",
			ForeignIndex:   3,
		},
	}, prs)
	assert.True(t, len(prs) > 0 && prs[0].HeadUntrusted)

	rvs, err := downloader.GetReviews(ctx, &base.PullRequest{Number: 1, ForeignIndex: 1})
	assert.NoError(t, err)
	assertReviewsEqual(t, []*base.Review{
		{
			IssueIndex:   1,
			ReviewerID:   527793,
			ReviewerName: "axifive",
			CreatedAt:    time.Date(2019, 11, 28, 8, 54, 41, 34000000, time.UTC),
			State:        "APPROVED",
		},
		{
			IssueIndex:   1,
			ReviewerID:   4102996,
			ReviewerName: "zeripath",
			CreatedAt:    time.Date(2019, 11, 28, 8, 54, 41, 34000000, time.UTC),
			State:        "APPROVED",
		},
	}, rvs)

	rvs, err = downloader.GetReviews(ctx, &base.PullRequest{Number: 2, ForeignIndex: 2})
	assert.NoError(t, err)
	assertReviewsEqual(t, []*base.Review{
		{
			IssueIndex:   2,
			ReviewerID:   4575606,
			ReviewerName: "real6543",
			CreatedAt:    time.Date(2019, 11, 28, 15, 56, 54, 104000000, time.UTC),
			State:        "APPROVED",
		},
	}, rvs)
}

func TestGitlabVersionProbeUsesMigrationContext(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	result := make(chan error, 1)
	go func() {
		_, err := NewGitlabDownloader(ctx, server.URL, "owner/repo", "")
		result <- err
	}()

	<-started
	cancel()
	assert.Error(t, <-result)
}

func gitlabClientMockSetup(t *testing.T) (*http.ServeMux, *httptest.Server, *gitlab.Client) {
	// mux is the HTTP request multiplexer used with the test server.
	mux := http.NewServeMux()

	// server is a test HTTP server used to provide mock API responses.
	server := httptest.NewServer(mux)

	// client is the Gitlab client being tested.
	client, err := gitlab.NewClient("", gitlab.WithBaseURL(server.URL))
	if err != nil {
		server.Close()
		t.Fatalf("Failed to create client: %v", err)
	}

	return mux, server, client
}

func gitlabClientMockTeardown(server *httptest.Server) {
	server.Close()
}

type reviewTestCase struct {
	repoID, prID, reviewerID int64
	reviewerName             string
	createdAt, updatedAt     *time.Time
	expectedCreatedAt        time.Time
}

func convertTestCase(t reviewTestCase) (func(w http.ResponseWriter, r *http.Request), base.Review) {
	var updatedAtField string
	if t.updatedAt == nil {
		updatedAtField = ""
	} else {
		updatedAtField = `"updated_at": "` + t.updatedAt.Format(time.RFC3339) + `",`
	}

	var createdAtField string
	if t.createdAt == nil {
		createdAtField = ""
	} else {
		createdAtField = `"created_at": "` + t.createdAt.Format(time.RFC3339) + `",`
	}

	handler := func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `
{
  "id": 5,
  "iid": `+strconv.FormatInt(t.prID, 10)+`,
  "project_id": `+strconv.FormatInt(t.repoID, 10)+`,
  "title": "Approvals API",
  "description": "Test",
  "state": "opened",
  `+createdAtField+`
  `+updatedAtField+`
  "merge_status": "cannot_be_merged",
  "approvals_required": 2,
  "approvals_left": 1,
  "approved_by": [
    {
      "user": {
        "name": "Administrator",
        "username": "`+t.reviewerName+`",
        "id": `+strconv.FormatInt(t.reviewerID, 10)+`,
        "state": "active",
        "avatar_url": "http://www.gravatar.com/avatar/e64c7d89f26bd1972efa854d13d7dd61?s=80\u0026d=identicon",
        "web_url": "http://localhost:3000/root"
      }
    }
  ]
}`)
	}
	review := base.Review{
		IssueIndex:   t.prID,
		ReviewerID:   t.reviewerID,
		ReviewerName: t.reviewerName,
		CreatedAt:    t.expectedCreatedAt,
		State:        "APPROVED",
	}

	return handler, review
}

func TestGitlabGetReviews(t *testing.T) {
	mux, server, client := gitlabClientMockSetup(t)
	defer gitlabClientMockTeardown(server)

	var repoID int64 = 1324
	ctx := t.Context()
	downloader := &GitlabDownloader{
		client: client,
		repoID: repoID,
	}

	createdAt := time.Date(2020, 4, 19, 19, 24, 21, 0, time.UTC)

	for _, testCase := range []reviewTestCase{
		{
			repoID:            repoID,
			prID:              1,
			reviewerID:        801,
			reviewerName:      "someone1",
			createdAt:         nil,
			updatedAt:         &createdAt,
			expectedCreatedAt: createdAt,
		},
		{
			repoID:            repoID,
			prID:              2,
			reviewerID:        802,
			reviewerName:      "someone2",
			createdAt:         &createdAt,
			updatedAt:         nil,
			expectedCreatedAt: createdAt,
		},
		{
			repoID:            repoID,
			prID:              3,
			reviewerID:        803,
			reviewerName:      "someone3",
			createdAt:         nil,
			updatedAt:         nil,
			expectedCreatedAt: time.Now(),
		},
	} {
		mock, review := convertTestCase(testCase)
		mux.HandleFunc(fmt.Sprintf("/api/v4/projects/%d/merge_requests/%d/approvals", testCase.repoID, testCase.prID), mock)

		rvs, err := downloader.GetReviews(ctx, &base.Issue{Number: testCase.prID, ForeignIndex: testCase.prID})
		assert.NoError(t, err)
		assertReviewsEqual(t, []*base.Review{&review}, rvs)
	}

	mux.HandleFunc(fmt.Sprintf("/api/v4/projects/%d/merge_requests/4/approvals", repoID), func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"approved_by": [{"user": null}]}`)
	})
	rvs, err := downloader.GetReviews(ctx, &base.Issue{Number: 4, ForeignIndex: 4})
	require.NoError(t, err)
	assert.Empty(t, rvs)

	t.Run("diff notes with missing approvals", func(t *testing.T) {
		prPath := fmt.Sprintf("/api/v4/projects/%d/merge_requests/5", repoID)
		var discussionRequests atomic.Int32
		const timestamp = `"created_at":"2020-04-19T19:24:21Z"`
		const currentPosition = `{"position_type":"text","head_sha":"current","new_path":"file.go","old_line":8,"new_line":10,
			"line_range":{"start":{"old_line":7,"new_line":9}}}`
		mux.HandleFunc(prPath+"/discussions", func(w http.ResponseWriter, _ *http.Request) {
			discussionRequests.Add(1)
			fmt.Fprint(w, `[
				{"notes":[
					{"id":1,"body":"Root","author":{"id":12,"username":"alice"},"resolved":true,
					 "position":`+currentPosition+`,`+timestamp+`},
					{"id":2,"body":"Reply","author":{"id":34,"username":"bob"},"resolved":true,
					 "position":`+currentPosition+`,`+timestamp+`},
					{"id":3,"internal":true,"position":`+currentPosition+`},
					{"id":4,"body":"resolved all threads","system":true,"position":`+currentPosition+`,`+timestamp+`}
				]},
				{"notes":[{"id":6,"body":"Deleted line",`+timestamp+`,"position":{
					"position_type":"text","head_sha":"current","new_path":"file.go","old_line":6,"new_line":null
				}}]},
				{"notes":[{"id":7,"body":"Whole file",`+timestamp+`,"position":{
					"position_type":"file","head_sha":"current","new_path":"file.go"
				}}]},
				{"notes":[{"id":8,"body":"Image",`+timestamp+`,"position":{"position_type":"image"}}]},
				{"notes":[{"id":9,"body":"Timeline",`+timestamp+`}]}
			]`)
		})
		mux.HandleFunc(prPath+"/resource_state_events", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `[]`)
		})
		mux.HandleFunc(prPath+"/approvals", http.NotFound)

		pr := &base.PullRequest{Number: 15, ForeignIndex: 5, Context: &gitlabIssueContext{IsMergeRequest: true}}
		comments, _, err := downloader.GetComments(t.Context(), pr)
		require.NoError(t, err)
		require.Len(t, comments, 3)
		assert.Equal(t, []int64{4, 8, 9}, []int64{comments[0].Index, comments[1].Index, comments[2].Index})

		reviews, err := downloader.GetReviews(t.Context(), pr)
		require.NoError(t, err)
		expected := make([]*base.Review, 0, 4)
		for _, comment := range []*base.ReviewComment{
			{ID: 1, Content: "Root", PosterID: 12, PosterName: "alice", TreePath: "file.go", CommitID: "current", OriginalLine: 10, OriginalStartLine: 9, Resolved: true},
			{ID: 2, InReplyTo: 1, Content: "Reply", PosterID: 34, PosterName: "bob", TreePath: "file.go", CommitID: "current", OriginalLine: 10, OriginalStartLine: 9, Resolved: true},
			{ID: 6, Content: "Deleted line", TreePath: "file.go", CommitID: "current", OriginalLine: -6},
			{ID: 7, Content: "Whole file", TreePath: "file.go", CommitID: "current"},
		} {
			comment.CreatedAt = createdAt
			expected = append(expected, newCommentReview(pr.Number, comment))
		}
		assertReviewsEqual(t, expected, reviews)
		assert.EqualValues(t, 1, discussionRequests.Load())
	})
}

func TestGitlabSkipsConfidentialIssuesAndInternalNotes(t *testing.T) {
	mux, server, client := gitlabClientMockSetup(t)
	defer gitlabClientMockTeardown(server)
	downloader := &GitlabDownloader{client: client, repoID: 1, maxPerPage: 100}
	const timestamps = `"created_at": "2020-01-01T00:00:00Z", "updated_at": "2020-01-01T00:00:00Z"`
	empty := func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `[]`) }
	mux.HandleFunc("/api/v4/projects/1/issues", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[{"iid": 1, "author": {}, `+timestamps+`}, {"iid": 2, "confidential": true}]`)
	})
	mux.HandleFunc("/api/v4/projects/1/issues/1/award_emoji", empty)
	mux.HandleFunc("/api/v4/projects/1/issues/1/discussions", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[{"notes": [{"id": 1, `+timestamps+`}, {"internal": true}]}]`)
	})
	mux.HandleFunc("/api/v4/projects/1/issues/1/resource_state_events", empty)

	issues, _, err := downloader.GetIssues(t.Context(), 1, 100)
	require.NoError(t, err)
	require.Len(t, issues, 1)
	assert.EqualValues(t, 3, downloader.iidResolver.generatePullRequestNumber(1))

	comments, _, err := downloader.GetComments(t.Context(), issues[0])
	require.NoError(t, err)
	require.Len(t, comments, 1)
	assert.EqualValues(t, 1, comments[0].Index)
}

func TestAwardsToReactions(t *testing.T) {
	downloader := &GitlabDownloader{}
	// yes gitlab can have duplicated reactions (https://gitlab.com/jaywink/socialhome/-/issues/24)
	testResponse := `
[
  {
    "name": "thumbsup",
    "user": {
      "id": 1241334,
      "username": "lafriks"
    }
  },
  {
    "name": "thumbsup",
    "user": {
      "id": 1241334,
      "username": "lafriks"
    }
  },
  {
    "name": "thumbsup",
    "user": {
      "id": 4575606,
      "username": "real6543"
    }
  }
]
`
	var awards []*gitlab.AwardEmoji
	assert.NoError(t, json.Unmarshal([]byte(testResponse), &awards))

	reactions := downloader.awardsToReactions(awards)
	assert.Equal(t, []*base.Reaction{
		{
			UserName: "lafriks",
			UserID:   1241334,
			Content:  "thumbsup",
		},
		{
			UserName: "real6543",
			UserID:   4575606,
			Content:  "thumbsup",
		},
	}, reactions)
}

func TestNoteToComment(t *testing.T) {
	downloader := &GitlabDownloader{}

	now := time.Now()
	for _, testCase := range []struct {
		id          int64
		body        string
		system      bool
		commentType string
		meta        map[string]any
	}{
		{1, "This is a regular comment", false, "", map[string]any{}},
		{2, "enabled an automatic merge for abcd1234", true, "pull_scheduled_merge", map[string]any{}},
		{3, "changed target branch from `master` to `main`", true, "change_target_branch", map[string]any{"OldRef": "master", "NewRef": "main"}},
		{4, "canceled the automatic merge", true, "pull_cancel_scheduled_merge", map[string]any{}},
	} {
		note := gitlab.Note{
			ID: testCase.id,
			Author: gitlab.NoteAuthor{
				ID:       72,
				Email:    "test@example.com",
				Username: "test",
			},
			Body:      testCase.body,
			CreatedAt: &now,
			System:    testCase.system,
		}
		assert.Equal(t, base.Comment{
			IssueIndex:  17,
			Index:       testCase.id,
			PosterID:    72,
			PosterName:  "test",
			PosterEmail: "test@example.com",
			CommentType: testCase.commentType,
			Content:     testCase.body,
			Created:     now,
			Meta:        testCase.meta,
		}, *downloader.convertNoteToComment(17, &note))
	}
}

func TestGitlabIIDResolver(t *testing.T) {
	r := gitlabIIDResolver{}
	r.recordIssueIID(1)
	r.recordIssueIID(2)
	r.recordIssueIID(3)
	r.recordIssueIID(2)
	assert.EqualValues(t, 4, r.generatePullRequestNumber(1))
	assert.EqualValues(t, 13, r.generatePullRequestNumber(10))

	assert.Panics(t, func() {
		r := gitlabIIDResolver{}
		r.recordIssueIID(1)
		assert.EqualValues(t, 2, r.generatePullRequestNumber(1))
		r.recordIssueIID(3) // the generation procedure has been started, it shouldn't accept any new issue IID, so it panics
	})
}
