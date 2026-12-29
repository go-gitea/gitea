// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"gitea.dev/modules/json"
	base "gitea.dev/modules/migration"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGraphQLPullRequestParsing(t *testing.T) {
	var response gqlPullRequestsResponse
	require.NoError(t, json.Unmarshal([]byte(`{"repository":{"pullRequests":{"nodes":[{
		"id":"PR7","number":7,"title":"add feature","body":"does the thing","state":"MERGED",
		"createdAt":"2023-05-01T00:00:00Z","updatedAt":"2023-06-01T00:00:00Z",
		"closedAt":"2023-06-01T00:00:00Z","mergedAt":"2023-06-01T00:00:00Z",
		"author":{"login":"contributor","databaseId":4242},"isDraft":true,
		"mergeCommit":{"oid":"abc123"},"headRefName":"feature-x","headRefOid":"deadbeef",
		"baseRefName":"main","baseRefOid":"cafebabe",
		"headRepository":{"name":"gitea","url":"https://github.com/contributor/gitea"},
		"headRepositoryOwner":{"login":"contributor"},
		"baseRepository":{"name":"gitea","owner":{"login":"go-gitea"}},
		"comments":{"nodes":[{"id":"IC7","databaseId":400}]},
		"reviews":{"pageInfo":{"hasNextPage":true,"endCursor":"REVIEWS"},"nodes":[{
			"databaseId":900,"state":"CHANGES_REQUESTED","body":"please fix",
			"createdAt":"2023-05-03T00:00:00Z","submittedAt":"2023-05-03T01:00:00Z",
			"author":{"login":"reviewer","databaseId":77},"commit":{"oid":"sha1sha"}
		}]},
		"reviewThreads":{"pageInfo":{"hasNextPage":true,"endCursor":"THREADS"},"nodes":[{
			"id":"THREAD950","isResolved":true,"subjectType":"LINE","diffSide":"LEFT","startDiffSide":"LEFT",
			"comments":{"pageInfo":{"hasNextPage":true,"endCursor":"COMMENTS"},"nodes":[{
				"id":"RC950","databaseId":950,"body":"nit here","path":"main.go","diffHunk":"@@ -1 +1 @@",
				"line":18,"startLine":15,"originalLine":21,"originalStartLine":14,
				"originalCommit":{"oid":"original"},"author":{"__typename":"Bot","login":"lint","databaseId":78},
				"pullRequestReview":{"databaseId":900}
			}]}
		},{
			"subjectType":"LINE","isOutdated":true,"diffSide":"RIGHT",
			"comments":{"nodes":[{"id":"RC952","databaseId":952,"body":"outdated","line":null,"originalLine":12,
				"originalCommit":null,"author":{"login":"reviewer","databaseId":77},"pullRequestReview":{"databaseId":900}}]}
		}]},
		"reviewRequests":{"nodes":[{"requestedReviewer":{"__typename":"Bot","login":"pending-rev","databaseId":88}},
			{"requestedReviewer":{"__typename":"Team"}},{"requestedReviewer":null}]}
	}]}}}`), &response))
	downloader := newGithubTestDownloader(t, func(writer http.ResponseWriter, request *http.Request) {
		var payload graphQLRequest
		assert.NoError(t, json.NewDecoder(request.Body).Decode(&payload))
		switch payload.Query {
		case graphQLReviewsSweepQuery:
			assert.Equal(t, map[string]any{"id": "PR7", "cursor": "REVIEWS"}, payload.Variables)
			_, _ = io.WriteString(writer, `{"data":{"node":{"conn":{"nodes":[{"databaseId":901,"state":"DISMISSED","author":{"login":"author","databaseId":42}}]}}}}`)
		case graphQLReviewThreadsSweepQuery:
			assert.Equal(t, map[string]any{"id": "PR7", "cursor": "THREADS"}, payload.Variables)
			_, _ = io.WriteString(writer, `{"data":{"node":{"conn":{"nodes":[{
				"subjectType":"FILE","diffSide":"RIGHT",
				"comments":{"nodes":[{"id":"RC953","databaseId":953,"path":"main.go","line":1,"originalLine":1,
					"author":{"login":"reviewer","databaseId":77},"pullRequestReview":{"databaseId":900}}]}
			},{
				"subjectType":"LINE","diffSide":"RIGHT",
				"comments":{"nodes":[{"id":"RC954","databaseId":954,"body":"legacy","line":7,
					"author":{"login":"author","databaseId":42},"pullRequestReview":null}]}
			}]}}}}`)
		case graphQLReviewCommentsSweepQuery:
			assert.Equal(t, map[string]any{"id": "THREAD950", "cursor": "COMMENTS"}, payload.Variables)
			_, _ = io.WriteString(writer, `{"data":{"node":{"conn":{"nodes":[{
				"id":"RC951","databaseId":951,"body":"reply","line":18,"startLine":15,"originalLine":21,"originalStartLine":14,
				"author":{"login":"author","databaseId":42},"pullRequestReview":{"databaseId":901}
			}]}}}}`)
		case graphQLNodeReactionsQuery:
			assert.Equal(t, []any{"IC7", "RC950", "RC951", "RC952", "RC953", "RC954"}, payload.Variables["ids"])
			_, _ = io.WriteString(writer, `{"data":{"nodes":[
				{"id":"IC7","reactions":{"nodes":[{"content":"HEART","user":{"login":"author","databaseId":42}}]}},
				{"id":"RC950","reactions":{"nodes":[{"content":"THUMBS_UP","user":{"login":"author","databaseId":42}}]}}
			]}}`)
		case graphQLTimelineBatchQuery:
			_, _ = io.WriteString(writer, `{"data":{"nodes":[]}}`)
		default:
			assert.Fail(t, "unexpected request", "%s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusBadRequest)
		}
	})
	prefetched := map[string]*gqlPrefetched{}
	pr, err := downloader.convertGraphQLPullRequest(t.Context(), &response.Repository.PullRequests.Nodes[0], prefetched)
	require.NoError(t, err)
	require.NoError(t, downloader.enrichGraphQLPage(t.Context(), prefetched))
	merged := time.Date(2023, 6, 1, 0, 0, 0, 0, time.UTC)
	assert.Equal(t, &base.PullRequest{
		Number: 7, Title: "add feature", Content: "does the thing", State: "closed", PosterID: 4242, PosterName: "contributor",
		Created: time.Date(2023, 5, 1, 0, 0, 0, 0, time.UTC), Updated: merged, Closed: &merged,
		Merged: true, MergedTime: &merged, IsDraft: true, MergeCommitSHA: "abc123", ForeignIndex: 7,
		Head:     base.PullRequestBranch{Ref: "feature-x", SHA: "deadbeef", OwnerName: "contributor", RepoName: "gitea", CloneURL: "https://github.com/contributor/gitea.git"},
		Base:     base.PullRequestBranch{Ref: "main", SHA: "cafebabe", OwnerName: "go-gitea", RepoName: "gitea"},
		PatchURL: downloader.baseURL + "/o/r/pull/7.patch", Labels: []*base.Label{}, Context: pr.Context,
	}, pr)
	comments, _, err := downloader.GetComments(t.Context(), pr)
	require.NoError(t, err)
	require.Len(t, comments, 1)
	assert.Equal(t, []*base.Reaction{{UserName: "author", UserID: 42, Content: "heart"}}, comments[0].Reactions)
	reviews, err := downloader.GetReviews(t.Context(), pr)
	require.NoError(t, err)
	assert.Equal(t, []*base.Review{
		{
			IssueIndex: 7, ReviewerID: 42, ReviewerName: "author", State: base.ReviewStateCommented,
			Comments: []*base.ReviewComment{{ID: 954, Content: "legacy", Line: 7, PosterID: 42, PosterName: "author"}},
		},
		{
			ID: 900, IssueIndex: 7, ReviewerID: 77, ReviewerName: "reviewer", Content: "please fix", State: "CHANGES_REQUESTED", CommitID: "sha1sha",
			CreatedAt: time.Date(2023, 5, 3, 1, 0, 0, 0, time.UTC),
			Comments: []*base.ReviewComment{
				{
					ID: 950, Content: "nit here", TreePath: "main.go", DiffHunk: "@@ -1 +1 @@", Line: -18, StartLine: -15,
					OriginalLine: -21, OriginalStartLine: -14, CommitID: "original", PosterID: 78, PosterName: "lint[bot]", Resolved: true,
					Reactions: []*base.Reaction{{UserName: "author", UserID: 42, Content: "+1"}},
				},
				{ID: 952, Content: "outdated", OriginalLine: 12, Outdated: true, PosterID: 77, PosterName: "reviewer"},
				{ID: 953, TreePath: "main.go", PosterID: 77, PosterName: "reviewer"},
			},
		},
		{
			ID: 901, IssueIndex: 7, ReviewerID: 42, ReviewerName: "author", State: base.ReviewStateCommented, Dismissed: true,
			Comments: []*base.ReviewComment{{
				ID: 951, InReplyTo: 950, Content: "reply", Line: -18, StartLine: -15,
				OriginalLine: -21, OriginalStartLine: -14, PosterID: 42, PosterName: "author", Resolved: true,
			}},
		},
		{IssueIndex: 7, ReviewerID: 88, ReviewerName: "pending-rev[bot]", State: base.ReviewStateRequestReview},
	}, reviews)
}

func TestGraphQLCommentOverflowFallsBackToREST(t *testing.T) {
	downloader := newGithubTestDownloader(t, func(writer http.ResponseWriter, request *http.Request) {
		if strings.HasSuffix(request.URL.Path, "/issues/7/comments") {
			_, _ = io.WriteString(writer, `[{"id":500,"body":"REST comment"}]`)
		} else {
			_, _ = io.WriteString(writer, `[]`)
		}
	})
	downloader.SkipReactions = true
	node := &gqlPullRequest{gqlIssue: gqlIssue{Number: 7}}
	node.Comments.PageInfo.HasNextPage = true
	pr, err := downloader.convertGraphQLPullRequest(t.Context(), node, map[string]*gqlPrefetched{})
	require.NoError(t, err)
	comments, _, err := downloader.GetComments(t.Context(), pr)
	require.NoError(t, err)
	assert.Equal(t, []*base.Comment{{IssueIndex: 7, Index: 500, Content: "REST comment"}}, comments)
}
