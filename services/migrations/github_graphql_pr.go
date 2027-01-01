// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"context"
	"fmt"
	"time"

	base "gitea.dev/modules/migration"
)

const graphQLPRFields = "mergedAt isDraft mergeCommit{oid} headRefName headRefOid baseRefName baseRefOid headRepository{name url} headRepositoryOwner{login} baseRepository{name owner{login}}"

const (
	gqlReviewFields        = "databaseId state body createdAt submittedAt author{" + gqlActorFields + "} commit{oid}"
	gqlReviewCommentFields = "id databaseId body path diffHunk author{" + gqlActorFields + "} createdAt updatedAt " +
		"line startLine originalLine originalStartLine originalCommit{oid} pullRequestReview{databaseId}"
	gqlReviewThreadFields = "id isResolved isOutdated subjectType diffSide startDiffSide " +
		"comments(first:50){" + gqlPageInfoFields + " nodes{" + gqlReviewCommentFields + "}}"
)

var graphQLPRDiscussion = fmt.Sprintf(`
        reviews(first:50){%[1]s nodes{%[2]s}}
        reviewRequests(first:%[3]d){%[1]s nodes{requestedReviewer{%[4]s}}}
        reviewThreads(first:%[5]d){%[1]s nodes{%[6]s}}`,
	gqlPageInfoFields, gqlReviewFields, graphQLReviewRequestPageSize, gqlReviewerFields, graphQLReviewThreadPageSize, gqlReviewThreadFields)

var (
	graphQLReviewsSweepQuery        = nodeConnQuery("PullRequest", "reviews", gqlReviewFields)
	graphQLReviewRequestsSweepQuery = nodeConnQuery("PullRequest", "reviewRequests", "requestedReviewer{"+gqlReviewerFields+"}")
	graphQLReviewThreadsSweepQuery  = nodeConnQuery("PullRequest", "reviewThreads", gqlReviewThreadFields)
	graphQLReviewCommentsSweepQuery = nodeConnQuery("PullRequestReviewThread", "comments", gqlReviewCommentFields)
)

func (g *GithubGraphQLDownloader) graphQLPullRequestsQuery() string {
	return g.graphQLContentQuery("pullRequests", graphQLPRFields, graphQLPRDiscussion)
}

type gqlRepoRef struct {
	Name  string   `json:"name"`
	URL   string   `json:"url"`
	Owner gqlActor `json:"owner"`
}

type gqlReviewComment struct {
	gqlComment
	Path              string    `json:"path"`
	DiffHunk          string    `json:"diffHunk"`
	Line              int       `json:"line"`
	StartLine         int       `json:"startLine"`
	OriginalLine      int       `json:"originalLine"`
	OriginalStartLine int       `json:"originalStartLine"`
	OriginalCommit    gqlCommit `json:"originalCommit"`
	Review            struct {
		DatabaseID int64 `json:"databaseId"`
	} `json:"pullRequestReview"`
}

type gqlReview struct {
	DatabaseID  int64      `json:"databaseId"`
	State       string     `json:"state"`
	Body        string     `json:"body"`
	CreatedAt   time.Time  `json:"createdAt"`
	SubmittedAt *time.Time `json:"submittedAt"`
	Author      gqlActor   `json:"author"`
	Commit      gqlCommit  `json:"commit"`
}

type gqlReviewRequest struct {
	RequestedReviewer *gqlActor `json:"requestedReviewer"`
}

type gqlReviewThread struct {
	ID            string                    `json:"id"`
	IsResolved    bool                      `json:"isResolved"`
	IsOutdated    bool                      `json:"isOutdated"`
	SubjectType   string                    `json:"subjectType"`
	DiffSide      string                    `json:"diffSide"`
	StartDiffSide string                    `json:"startDiffSide"`
	Comments      gqlConn[gqlReviewComment] `json:"comments"`
}

type gqlPullRequest struct {
	gqlIssue
	MergedAt       *time.Time                `json:"mergedAt"`
	IsDraft        bool                      `json:"isDraft"`
	MergeCommit    *gqlCommit                `json:"mergeCommit"`
	HeadRefName    string                    `json:"headRefName"`
	HeadRefOID     string                    `json:"headRefOid"`
	BaseRefName    string                    `json:"baseRefName"`
	BaseRefOID     string                    `json:"baseRefOid"`
	HeadRepo       *gqlRepoRef               `json:"headRepository"`
	HeadRepoOwner  *gqlActor                 `json:"headRepositoryOwner"`
	BaseRepo       *gqlRepoRef               `json:"baseRepository"`
	Reviews        gqlConn[gqlReview]        `json:"reviews"`
	ReviewRequests gqlConn[gqlReviewRequest] `json:"reviewRequests"`
	ReviewThreads  gqlConn[gqlReviewThread]  `json:"reviewThreads"`
}

type gqlPullRequestsResponse struct {
	Repository struct {
		PullRequests gqlConn[gqlPullRequest] `json:"pullRequests"`
	} `json:"repository"`
}

func (g *GithubGraphQLDownloader) getPullRequestsGraphQL(ctx context.Context, page, perPage int) ([]*base.PullRequest, bool, error) {
	if page <= 1 {
		g.prCursor = ""
	}
	var resp gqlPullRequestsResponse
	if err := g.doGraphQLPage(ctx, g.graphQLPullRequestsQuery(), g.prCursor, graphQLPageSize(perPage, githubGraphQLPRPageSize), &resp); err != nil {
		return nil, false, err
	}
	conn := resp.Repository.PullRequests
	prefetched := map[string]*gqlPrefetched{}
	prs := make([]*base.PullRequest, 0, len(conn.Nodes))
	for i := range conn.Nodes {
		pr, err := g.convertGraphQLPullRequest(ctx, &conn.Nodes[i], prefetched)
		if err != nil {
			return nil, false, err
		}
		_ = CheckAndEnsureSafePR(pr, g.baseURL, g) // SECURITY: like the REST path
		prs = append(prs, pr)
	}
	if err := g.enrichGraphQLPage(ctx, prefetched); err != nil {
		return nil, false, err
	}
	g.prCursor = conn.PageInfo.EndCursor // only now, a failed page is retried from the same cursor
	return prs, !conn.PageInfo.HasNextPage, nil
}

func (g *GithubGraphQLDownloader) convertGraphQLPullRequest(ctx context.Context, node *gqlPullRequest, prefetchedByNodeID map[string]*gqlPrefetched) (*base.PullRequest, error) {
	issue, err := g.convertGraphQLIssue(ctx, &node.gqlIssue, prefetchedByNodeID)
	if err != nil {
		return nil, err
	}
	if prefetched, ok := issue.Context.(*gqlPrefetched); ok {
		if prefetched.reviews, err = g.prefetchReviews(ctx, node, prefetched.reactionTargets); err != nil {
			return nil, err
		}
	}
	pr := &base.PullRequest{
		Number:       issue.Number,
		Title:        issue.Title,
		PosterID:     issue.PosterID,
		PosterName:   issue.PosterName,
		Content:      issue.Content,
		Milestone:    issue.Milestone,
		State:        "closed", // REST reports a merged PR as closed
		Created:      issue.Created,
		Updated:      issue.Updated,
		Closed:       issue.Closed,
		Labels:       issue.Labels,
		Assignees:    issue.Assignees,
		IsLocked:     issue.IsLocked,
		Reactions:    issue.Reactions,
		ForeignIndex: issue.ForeignIndex,
		Context:      issue.Context,
		PatchURL:     fmt.Sprintf("%s/%s/%s/pull/%d.patch", g.baseURL, g.repoOwner, g.repoName, node.Number),
		Merged:       node.MergedAt != nil || node.State == "MERGED",
		MergedTime:   node.MergedAt,
		IsDraft:      node.IsDraft,
		Head:         base.PullRequestBranch{Ref: node.HeadRefName, SHA: node.HeadRefOID},
		Base:         base.PullRequestBranch{Ref: node.BaseRefName, SHA: node.BaseRefOID},
	}
	if node.State == "OPEN" {
		pr.State = "open"
	}
	if node.MergeCommit != nil {
		pr.MergeCommitSHA = node.MergeCommit.OID
	}
	if node.HeadRepoOwner != nil {
		pr.Head.OwnerName = node.HeadRepoOwner.Login
	}
	if node.HeadRepo != nil {
		pr.Head.RepoName = node.HeadRepo.Name
		pr.Head.CloneURL = node.HeadRepo.URL + ".git"
	}
	if node.BaseRepo != nil {
		pr.Base.RepoName = node.BaseRepo.Name
		pr.Base.OwnerName = node.BaseRepo.Owner.Login
	}
	return pr, nil
}

func (g *GithubGraphQLDownloader) prefetchReviews(ctx context.Context, node *gqlPullRequest, reactionTargets map[string]*[]*base.Reaction) ([]*base.Review, error) {
	reviews, err := allNodes(ctx, g, graphQLReviewsSweepQuery, node.ID, node.Reviews)
	if err != nil {
		return nil, err
	}
	requests, err := allNodes(ctx, g, graphQLReviewRequestsSweepQuery, node.ID, node.ReviewRequests)
	if err != nil {
		return nil, err
	}
	threads, err := allNodes(ctx, g, graphQLReviewThreadsSweepQuery, node.ID, node.ReviewThreads)
	if err != nil {
		return nil, err
	}
	commentsByReview := make(map[int64][]*base.ReviewComment)
	for _, thread := range threads {
		comments, err := allNodes(ctx, g, graphQLReviewCommentsSweepQuery, thread.ID, thread.Comments)
		if err != nil {
			return nil, err
		}
		for i, source := range comments {
			comment := convertGraphQLReviewComment(source, thread)
			if i > 0 {
				comment.InReplyTo = comments[0].DatabaseID
			}
			commentsByReview[source.Review.DatabaseID] = append(commentsByReview[source.Review.DatabaseID], comment)
			if reactionTargets != nil {
				reactionTargets[source.ID] = &comment.Reactions
			}
		}
	}
	result := attachReviewComments(node.Number, convertGraphQLReviews(node.Number, reviews), commentsByReview)
	for _, request := range requests {
		if reviewer := request.RequestedReviewer; reviewer != nil && reviewer.Login != "" {
			result = append(result, &base.Review{
				IssueIndex:   node.Number,
				ReviewerID:   reviewer.DatabaseID,
				ReviewerName: reviewer.Login,
				State:        base.ReviewStateRequestReview,
			})
		}
	}
	return result, nil
}

func convertGraphQLReviewComment(source gqlReviewComment, thread gqlReviewThread) *base.ReviewComment {
	comment := &base.ReviewComment{
		ID:         source.DatabaseID,
		Content:    source.Body,
		TreePath:   source.Path,
		DiffHunk:   source.DiffHunk,
		CommitID:   source.OriginalCommit.OID,
		PosterID:   source.Author.DatabaseID,
		PosterName: source.Author.Login,
		Resolved:   thread.IsResolved,
		CreatedAt:  source.CreatedAt,
		UpdatedAt:  source.UpdatedAt,
	}
	if thread.SubjectType == "LINE" {
		comment.Outdated = thread.IsOutdated
		comment.StartLine, comment.Line = signedLines(source.StartLine, source.Line, thread.StartDiffSide, thread.DiffSide)
		comment.OriginalStartLine, comment.OriginalLine = signedLines(source.OriginalStartLine, source.OriginalLine, thread.StartDiffSide, thread.DiffSide)
	}
	return comment
}

func convertGraphQLReviews(issueIndex int64, sourceReviews []gqlReview) []*base.Review {
	reviews := make([]*base.Review, 0, len(sourceReviews))
	for _, sourceReview := range sourceReviews {
		review := &base.Review{
			ID:           sourceReview.DatabaseID,
			IssueIndex:   issueIndex,
			ReviewerID:   sourceReview.Author.DatabaseID,
			ReviewerName: sourceReview.Author.Login,
			Content:      sourceReview.Body,
			CreatedAt:    sourceReview.CreatedAt,
			State:        sourceReview.State,
			CommitID:     sourceReview.Commit.OID,
		}
		if sourceReview.SubmittedAt != nil {
			review.CreatedAt = *sourceReview.SubmittedAt
		}
		if sourceReview.State == "DISMISSED" {
			review.State = base.ReviewStateCommented
			review.Dismissed = true
		}
		reviews = append(reviews, review)
	}
	return reviews
}
