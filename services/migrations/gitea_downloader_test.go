// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitea.dev/models/unittest"
	"gitea.dev/modules/json"
	base "gitea.dev/modules/migration"
	gitea_sdk "gitea.dev/sdk"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGiteaDownloadRepo(t *testing.T) {
	token := os.Getenv("GITEA_TEST_OFFICIAL_SITE_TOKEN")
	liveMode := token != ""

	_, callerFile, _, _ := runtime.Caller(0)
	fixtureDir := filepath.Join(filepath.Dir(callerFile), "_mock_data/TestGiteaDownloadRepo")
	mockServer := unittest.NewMockWebServer(t, "https://gitea.com", fixtureDir, liveMode)

	ctx := t.Context()
	downloader, err := NewGiteaDownloader(ctx, mockServer.URL, "gitea/test_repo", "", "", token)
	require.NoError(t, err, "NewGiteaDownloader error occur")
	require.NotNil(t, downloader, "NewGiteaDownloader is nil")

	repo, err := downloader.GetRepoInfo(ctx)
	assert.NoError(t, err)
	assertRepositoryEqual(t, &base.Repository{
		Name:          "test_repo",
		Owner:         "gitea",
		IsPrivate:     false,
		Description:   "Test repository for testing migration from gitea to gitea",
		Website:       mockServer.URL + "/test-repo",
		CloneURL:      mockServer.URL + "/gitea/test_repo.git",
		OriginalURL:   mockServer.URL + "/gitea/test_repo",
		DefaultBranch: "master",
	}, repo)

	topics, err := downloader.GetTopics(ctx)
	assert.NoError(t, err)
	sort.Strings(topics)
	assert.Equal(t, []string{"ci", "gitea", "migration", "test"}, topics)

	labels, err := downloader.GetLabels(ctx)
	assert.NoError(t, err)
	assertLabelsEqual(t, []*base.Label{
		{
			Name:  "Bug",
			Color: "e11d21",
		},
		{
			Name:  "Enhancement",
			Color: "207de5",
		},
		{
			Name:        "Feature",
			Color:       "0052cc",
			Description: "a feature request",
		},
		{
			Name:  "Invalid",
			Color: "d4c5f9",
		},
		{
			Name:  "Question",
			Color: "fbca04",
		},
		{
			Name:  "Valid",
			Color: "53e917",
		},
	}, labels)

	milestones, err := downloader.GetMilestones(ctx)
	assert.NoError(t, err)
	assertMilestonesEqual(t, []*base.Milestone{
		{
			Title:       "V1",
			Description: "Generate Content",
			Created:     time.Unix(0, 0),
			Updated:     new(time.Unix(0, 0)),
			Closed:      new(time.Date(2020, 9, 1, 18, 36, 46, 0, time.UTC)),
			State:       "closed",
		},
		{
			Title:    "V2 Finalize",
			Created:  time.Unix(0, 0),
			Deadline: new(time.Date(2020, 9, 4, 23, 59, 59, 0, time.UTC)),
			Updated:  new(time.Date(2022, 11, 13, 5, 29, 15, 0, time.UTC)),
			State:    "open",
		},
	}, milestones)

	releases, err := downloader.GetReleases(ctx)
	assert.NoError(t, err)
	assertReleasesEqual(t, []*base.Release{
		{
			Name:            "First Release",
			TagName:         "V1",
			TargetCommitish: "master",
			Body:            "as title",
			Draft:           false,
			Prerelease:      false,
			Latest:          true,
			Created:         time.Date(2020, 9, 1, 17, 30, 32, 0, time.UTC),
			Published:       time.Date(2020, 9, 1, 17, 30, 32, 0, time.UTC),
			PublisherID:     689,
			PublisherName:   "6543",
			PublisherEmail:  "689+6543@noreply.gitea.com",
		},
		{
			Name:            "Second Release",
			TagName:         "v2-rc1",
			TargetCommitish: "master",
			Body:            "this repo has:\r\n* reactions\r\n* wiki\r\n* issues  (open/closed)\r\n* pulls (open/closed/merged) (external/internal)\r\n* pull reviews\r\n* projects\r\n* milestones\r\n* labels\r\n* releases\r\n\r\nto test migration against",
			Draft:           false,
			Prerelease:      true,
			Created:         time.Date(2020, 9, 1, 18, 2, 43, 0, time.UTC),
			Published:       time.Date(2020, 9, 1, 18, 2, 43, 0, time.UTC),
			PublisherID:     689,
			PublisherName:   "6543",
			PublisherEmail:  "689+6543@noreply.gitea.com",
		},
	}, releases)

	issues, isEnd, err := downloader.GetIssues(ctx, 1, 50)
	assert.NoError(t, err)
	assert.True(t, isEnd)
	assert.Len(t, issues, 7)
	assert.Equal(t, "open", issues[0].State)

	issues, isEnd, err = downloader.GetIssues(ctx, 3, 2)
	assert.NoError(t, err)
	assert.False(t, isEnd)

	assertIssuesEqual(t, []*base.Issue{
		{
			Number:      4,
			Title:       "what is this repo about?",
			Content:     "",
			Milestone:   "V1",
			PosterID:    -1,
			PosterName:  "Ghost",
			PosterEmail: "-1+ghost@noreply.gitea.com",
			State:       "closed",
			IsLocked:    true,
			Created:     time.Unix(1598975321, 0),
			Updated:     time.Unix(1598975400, 0),
			Labels: []*base.Label{{
				Name:        "Question",
				Color:       "fbca04",
				Description: "",
			}},
			Reactions: []*base.Reaction{
				{
					UserID:   689,
					UserName: "6543",
					Content:  "gitea",
				},
				{
					UserID:   689,
					UserName: "6543",
					Content:  "laugh",
				},
			},
			Closed: new(time.Date(2020, 9, 1, 15, 49, 34, 0, time.UTC)),
		},
		{
			Number:      2,
			Title:       "Spam",
			Content:     ":(",
			Milestone:   "",
			PosterID:    689,
			PosterName:  "6543",
			PosterEmail: "689+6543@noreply.gitea.com",
			State:       "closed",
			IsLocked:    false,
			Created:     time.Unix(1598919780, 0),
			Updated:     time.Unix(1598969497, 0),
			Labels: []*base.Label{{
				Name:        "Invalid",
				Color:       "d4c5f9",
				Description: "",
			}},
			Closed: new(time.Unix(1598969497, 0)),
		},
	}, issues)

	comments, _, err := downloader.GetComments(ctx, &base.Issue{Number: 4, ForeignIndex: 4})
	assert.NoError(t, err)
	assertCommentsEqual(t, []*base.Comment{
		{
			IssueIndex:  4,
			PosterID:    689,
			PosterName:  "6543",
			PosterEmail: "689+6543@noreply.gitea.com",
			Created:     time.Unix(1598975370, 0),
			Updated:     time.Unix(1599070865, 0),
			Content:     "a really good question!\n\nIt is the used as TESTSET for gitea2gitea repo migration function",
		},
		{
			IssueIndex:  4,
			PosterID:    -1,
			PosterName:  "Ghost",
			PosterEmail: "-1+ghost@noreply.gitea.com",
			Created:     time.Unix(1598975393, 0),
			Updated:     time.Unix(1598975393, 0),
			Content:     "Oh!",
		},
		{IssueIndex: 4, PosterID: 689, PosterName: "6543", PosterEmail: "689+6543@noreply.gitea.com", Created: time.Unix(1598975362, 0), Updated: time.Unix(1598975362, 0)},
		{IssueIndex: 4, PosterID: 689, PosterName: "6543", PosterEmail: "689+6543@noreply.gitea.com", Created: time.Unix(1598975368, 0), Updated: time.Unix(1598975368, 0), Content: "1"},
		{IssueIndex: 4, PosterID: 689, PosterName: "6543", PosterEmail: "689+6543@noreply.gitea.com", Created: time.Unix(1598975374, 0), Updated: time.Unix(1598975374, 0)},
		{IssueIndex: 4, PosterID: 689, PosterName: "6543", PosterEmail: "689+6543@noreply.gitea.com", Created: time.Unix(1598975400, 0), Updated: time.Unix(1598975400, 0), Content: "Resolved"},
	}, comments)

	prs, isEnd, err := downloader.GetPullRequests(ctx, 1, 50)
	assert.NoError(t, err)
	assert.True(t, isEnd)
	assert.Len(t, prs, 6)
	prs, isEnd, err = downloader.GetPullRequests(ctx, 1, 3)
	assert.NoError(t, err)
	assert.False(t, isEnd)
	assert.Len(t, prs, 3)
	assertPullRequestEqual(t, &base.PullRequest{
		Number:      12,
		PosterID:    689,
		PosterName:  "6543",
		PosterEmail: "689+6543@noreply.gitea.com",
		Title:       "Dont Touch",
		Content:     "\r\nadd dont touch note",
		Milestone:   "V2 Finalize",
		State:       "closed",
		IsLocked:    false,
		Created:     time.Unix(1598982759, 0),
		Updated:     time.Unix(1599023425, 0),
		Closed:      new(time.Unix(1598982933, 0)),
		Assignees:   []string{"techknowlogick"},
		Base: base.PullRequestBranch{
			CloneURL:  "",
			Ref:       "master",
			SHA:       "d9e165e4c7ab6b701f0205d0ffb637e5d2856297",
			RepoName:  "test_repo",
			OwnerName: "gitea",
		},
		Head: base.PullRequestBranch{
			CloneURL:  mockServer.URL + "/6543-forks/test_repo.git",
			Ref:       "refs/pull/12/head",
			SHA:       "b6ab5d9ae000b579a5fff03f92c486da4ddf48b6",
			RepoName:  "test_repo",
			OwnerName: "6543-forks",
		},
		Merged:         true,
		MergedTime:     new(time.Unix(1598982934, 0)),
		MergeCommitSHA: "827aa28a907853e5ddfa40c8f9bc52471a2685fd",
	}, prs[1])

	reviews, err := downloader.GetReviews(ctx, &base.Issue{Number: 7, ForeignIndex: 7})
	assert.NoError(t, err)
	assertReviewsEqual(t, []*base.Review{
		{
			ID:           1770,
			IssueIndex:   7,
			ReviewerID:   689,
			ReviewerName: "6543",
			CommitID:     "187ece0cb6631e2858a6872e5733433bb3ca3b03",
			CreatedAt:    time.Date(2020, 9, 1, 16, 12, 58, 0, time.UTC),
			State:        base.ReviewStateCommented,
			Dismissed:    true,
			Comments: []*base.ReviewComment{
				{
					ID:         116561,
					InReplyTo:  0,
					Content:    "is one `\\newline` to less?",
					TreePath:   "README.md",
					DiffHunk:   "@@ -2,3 +2,3 @@\n \n-Test repository for testing migration from gitea 2 gitea\n\\ No newline at end of file\n+Test repository for testing migration from gitea 2 gitea",
					Line:       4,
					CommitID:   "187ece0cb6631e2858a6872e5733433bb3ca3b03",
					PosterID:   689,
					PosterName: "6543",
					Reactions:  nil,
					CreatedAt:  time.Date(2020, 9, 1, 16, 12, 58, 0, time.UTC),
					UpdatedAt:  time.Date(2024, 6, 3, 1, 18, 36, 0, time.UTC),
				},
			},
		},
		{
			ID:           1771,
			IssueIndex:   7,
			ReviewerID:   9,
			ReviewerName: "techknowlogick",
			CommitID:     "187ece0cb6631e2858a6872e5733433bb3ca3b03",
			CreatedAt:    time.Date(2020, 9, 1, 17, 6, 47, 0, time.UTC),
			State:        base.ReviewStateChangesRequested,
			Dismissed:    true,
			Content:      "I think this needs some changes",
		},
		{
			ID:           1772,
			IssueIndex:   7,
			ReviewerID:   9,
			ReviewerName: "techknowlogick",
			CommitID:     "187ece0cb6631e2858a6872e5733433bb3ca3b03",
			CreatedAt:    time.Date(2020, 9, 1, 17, 19, 51, 0, time.UTC),
			State:        base.ReviewStateApproved,
			Dismissed:    true,
			Official:     true,
			Content:      "looks good",
		},
	}, reviews)
}

func TestConvertGiteaReviewComments(t *testing.T) {
	for _, testCase := range []struct {
		name     string
		payload  string
		expected []*base.ReviewComment
	}{
		{
			name: "v29",
			payload: `[
				{"id": 1, "path": "file.go", "position": 12, "line": null, "side": "RIGHT", "start_line": null, "start_side": "LEFT",
				 "original_line": 9, "original_start_line": 4, "commit_id": "blame", "original_commit_id": "head",
				 "user": {"id": 1, "login": "alice"}, "resolver": {"id": 1}},
				{"id": 2, "path": "file.go", "position": 12, "line": null, "side": "RIGHT", "start_line": null, "start_side": "LEFT",
				 "original_line": 9, "original_start_line": 4, "in_reply_to_id": 1, "commit_id": "blame", "original_commit_id": "head",
				 "user": {"id": 2, "login": "bob"}},
				{"id": 3, "path": "file.go", "original_position": 7, "line": 7, "side": "LEFT", "start_line": 5, "start_side": "LEFT",
				 "original_line": 7, "original_start_line": 5, "commit_id": "head", "original_commit_id": "head", "user": {"id": 1, "login": "alice"}}
			]`,
			expected: []*base.ReviewComment{
				{ID: 1, TreePath: "file.go", OriginalLine: 9, OriginalStartLine: -4, Outdated: true, CommitID: "head", PosterID: 1, PosterName: "alice", Resolved: true},
				{ID: 2, TreePath: "file.go", OriginalLine: 9, OriginalStartLine: -4, Outdated: true, InReplyTo: 1, CommitID: "head", PosterID: 2, PosterName: "bob"},
				{ID: 3, TreePath: "file.go", Line: -7, StartLine: -5, OriginalLine: -7, OriginalStartLine: -5, CommitID: "head", PosterID: 1, PosterName: "alice"},
			},
		},
		{
			name: "legacy",
			payload: `[
				{"id": 1, "path": "file.go", "original_position": 7, "user": {"id": 1, "login": "alice"}},
				{"id": 2, "path": "file.go", "original_position": 7, "user": {"id": 2, "login": "bob"}},
				{"id": 3, "path": "other.go", "position": 7, "line": 7, "side": "RIGHT", "original_line": 7, "commit_id": "blame", "user": {"id": 2, "login": "bob"}},
				{"id": 4, "path": "other.go", "position": 7, "line": null, "side": "RIGHT", "original_line": 7, "commit_id": "blame", "user": {"id": 1, "login": "alice"}}
			]`,
			expected: []*base.ReviewComment{
				{ID: 1, TreePath: "file.go", Line: -7, PosterID: 1, PosterName: "alice"},
				{ID: 2, TreePath: "file.go", Line: -7, InReplyTo: 1, PosterID: 2, PosterName: "bob"},
				{ID: 3, TreePath: "other.go", Line: 7, CommitID: "blame", PosterID: 2, PosterName: "bob"},
				{ID: 4, TreePath: "other.go", Line: 7, Outdated: true, InReplyTo: 3, CommitID: "blame", PosterID: 1, PosterName: "alice"},
			},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			var comments []*gitea_sdk.PullReviewComment
			require.NoError(t, json.Unmarshal([]byte(testCase.payload), &comments))
			assert.Equal(t, testCase.expected, convertGiteaReviewComments(comments))
		})
	}
}

func TestGiteaDownloadCommentsPaging(t *testing.T) {
	for _, tc := range []struct {
		maxResponseItems, pageSize, commentCount, requests int
		paginated                                          bool
	}{
		{maxResponseItems: 2, pageSize: 2, commentCount: 2, requests: 2},
		{maxResponseItems: 2, pageSize: 2, commentCount: 3, requests: 1},
		{maxResponseItems: 2, pageSize: 2, commentCount: 4, requests: 3, paginated: true},
		{maxResponseItems: 0, pageSize: 10, commentCount: 0, requests: 1},
		{maxResponseItems: math.MaxInt, pageSize: 100, commentCount: 0, requests: 1},
	} {
		t.Run(fmt.Sprintf("maxResponseItems=%d/comments=%d", tc.maxResponseItems, tc.commentCount), func(t *testing.T) {
			commentRequests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/version":
					_, _ = w.Write([]byte(`{"version":"1.27.0"}`))
				case "/api/v1/settings/api":
					_, _ = fmt.Fprintf(w, `{"max_response_items":%d}`, tc.maxResponseItems)
				case "/api/v1/repos/o/r/issues/1/comments":
					commentRequests++
					comments := make([]string, tc.commentCount)
					for i := range comments {
						comments[i] = fmt.Sprintf(`{"id":%d,"user":{}}`, i+1)
					}
					if tc.paginated {
						page, _ := strconv.Atoi(r.URL.Query().Get("page"))
						comments = comments[(page-1)*tc.maxResponseItems : min(page*tc.maxResponseItems, len(comments))]
					}
					_, _ = w.Write([]byte("[" + strings.Join(comments, ",") + "]"))
				default:
					_, _ = w.Write([]byte(`[]`))
				}
			}))
			defer server.Close()

			downloader, err := NewGiteaDownloader(t.Context(), server.URL, "o/r", "", "", "")
			require.NoError(t, err)
			require.Equal(t, tc.pageSize, downloader.maxPerPage)

			comments, _, err := downloader.GetComments(t.Context(), &base.Issue{Number: 1})
			require.NoError(t, err)
			assert.Len(t, comments, tc.commentCount)
			assert.Equal(t, tc.requests, commentRequests)
		})
	}
}

func TestGiteaDownloadTimelineEvents(t *testing.T) {
	pages := []string{
		`[null,
			{"type":"comment","user":{}},
			{"type":"label","user":{},"label":null},
			{"type":"label","user":{"id":2,"login":"bob"},"body":"1","label":{"name":"bug"}},
			{"type":"milestone","user":{},"milestone":{"title":"v2"},"old_milestone":{"title":"v1"}},
			{"type":"change_title","user":{},"old_title":"a","new_title":"b"}]`,
		`[{"type":"merge_pull","user":{}}]`,
		`null`,
	}
	events := []*base.Comment{
		{IssueIndex: 1, CommentType: "label", PosterID: 2, PosterName: "bob", Content: "1", Meta: map[string]any{"LabelName": "bug"}},
		{IssueIndex: 1, CommentType: "milestone", Meta: map[string]any{"MilestoneTitle": "v2", "OldMilestoneTitle": "v1"}},
		{IssueIndex: 1, CommentType: "change_title", Meta: map[string]any{"OldTitle": "a", "NewTitle": "b"}},
		{IssueIndex: 1, CommentType: "merge_pull"},
	}
	for _, tc := range []struct {
		version  string
		requests int
		events   []*base.Comment
	}{
		{version: "1.16.0", requests: 3, events: events},
		{version: "29.0.0", requests: 1, events: events[:3]},
	} {
		t.Run(tc.version, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/version":
					_, _ = fmt.Fprintf(w, `{"version":%q}`, tc.version)
				case "/api/v1/repos/o/r/issues/1/timeline":
					_, _ = w.Write([]byte(pages[requests]))
					requests++
				default:
					_, _ = w.Write([]byte(`{}`))
				}
			}))
			defer server.Close()

			downloader, err := NewGiteaDownloader(t.Context(), server.URL, "o/r", "", "", "")
			require.NoError(t, err)
			comments, _, err := downloader.GetComments(t.Context(), &base.Issue{Number: 1, ForeignIndex: 1, Context: 0})
			require.NoError(t, err)
			assert.Equal(t, tc.events, comments)
			assert.Equal(t, tc.requests, requests)
		})
	}
}
