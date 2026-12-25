// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package issues

import (
	"context"
	"slices"
	"strconv"

	"gitea.dev/models/db"
	"gitea.dev/models/renderhelper"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/markup/markdown"

	"xorm.io/builder"
)

// CodeComments represents comments on code by using this structure: FILENAME -> LINE (+ == proposed; - == previous) -> COMMENTS
type CodeComments map[string]map[int64]CommentList

// FetchCodeComments will return a 2d-map: ["Path"]["Line"] = Comments at line
func FetchCodeComments(ctx context.Context, issue *Issue, currentUser *user_model.User, treePath string, showOutdatedComments bool) (CodeComments, error) {
	return fetchCodeCommentsByReview(ctx, issue, currentUser, nil, treePath, showOutdatedComments)
}

func fetchCodeCommentsByReview(ctx context.Context, issue *Issue, currentUser *user_model.User, review *Review, treePath string, showOutdatedComments bool) (CodeComments, error) {
	pathToLineToComment := make(CodeComments)
	if review == nil {
		review = &Review{ID: 0}
	}
	opts := FindCommentsOptions{
		Type:     CommentTypeCode,
		IssueID:  issue.ID,
		ReviewID: review.ID,
		TreePath: treePath,
	}

	comments, err := findCodeComments(ctx, opts, issue, currentUser, review, showOutdatedComments)
	if err != nil {
		return nil, err
	}

	for _, comment := range comments {
		if pathToLineToComment[comment.TreePath] == nil {
			pathToLineToComment[comment.TreePath] = make(map[int64]CommentList)
		}
		pathToLineToComment[comment.TreePath][comment.Line] = append(pathToLineToComment[comment.TreePath][comment.Line], comment)
	}
	return pathToLineToComment, nil
}

func findCodeComments(ctx context.Context, opts FindCommentsOptions, issue *Issue, currentUser *user_model.User, review *Review, showOutdatedComments bool) ([]*Comment, error) {
	var comments CommentList
	if review == nil {
		review = &Review{ID: 0}
	}
	opts.ExcludePendingReviews = review.ID == 0
	if currentUser != nil {
		opts.PendingReviewerID = currentUser.ID
	}
	conds := opts.ToConds()

	if !showOutdatedComments && review.ID == 0 {
		conds = conds.And(builder.Eq{"invalidated": false})
	}

	e := db.GetEngine(ctx)
	if err := e.Where(conds).
		Asc("comment.created_unix").
		Asc("comment.id").
		Find(&comments); err != nil {
		return nil, err
	}

	if err := issue.LoadRepo(ctx); err != nil {
		return nil, err
	}

	if err := comments.LoadPosters(ctx); err != nil {
		return nil, err
	}

	if err := comments.LoadAttachments(ctx); err != nil {
		return nil, err
	}

	if err := comments.LoadResolveDoers(ctx); err != nil {
		return nil, err
	}

	if err := comments.loadReactions(ctx, issue.Repo); err != nil {
		return nil, err
	}

	if err := comments.LoadReviews(ctx); err != nil {
		return nil, err
	}

	for _, comment := range comments {
		comment.Issue = issue
		if err := comment.RenderContent(ctx, issue.Repo); err != nil {
			return nil, err
		}
	}
	return comments, nil
}

// FetchCodeCommentsByLine fetches the code comments for a given treePath and line number
func FetchCodeCommentsByLine(ctx context.Context, issue *Issue, currentUser *user_model.User, treePath string, line int64) (CommentList, error) {
	opts := FindCommentsOptions{
		Type:     CommentTypeCode,
		IssueID:  issue.ID,
		TreePath: treePath,
		Line:     line,
	}
	return findCodeComments(ctx, opts, issue, currentUser, nil, true)
}

func (comments CommentList) CodeConversations() (conversations []CommentList) {
	for _, comment := range comments {
		index := slices.IndexFunc(conversations, func(conversation CommentList) bool {
			return conversation[0].CodeThreadID() == comment.CodeThreadID()
		})
		if index == -1 {
			conversations = append(conversations, CommentList{comment})
		} else {
			conversations[index] = append(conversations[index], comment)
		}
	}
	return conversations
}

func (comments CommentList) CodeConversation(comment *Comment) CommentList {
	return slices.DeleteFunc(slices.Clone(comments), func(other *Comment) bool {
		return other.CodeThreadID() != comment.CodeThreadID()
	})
}

func (c *Comment) RenderContent(ctx context.Context, repo *repo_model.Repository) (err error) {
	rctx := renderhelper.NewRenderContextRepoComment(ctx, repo, renderhelper.RepoCommentOptions{
		FootnoteContextID: strconv.FormatInt(c.ID, 10),
	})
	lines := c.CodeLines()
	if c.CommentMetaData != nil && c.CommentMetaData.CodeBeforeChange != nil {
		lines = *c.CommentMetaData.CodeBeforeChange
	}
	if c.Type == CommentTypeCode && (lines.Start < 0) == (lines.End < 0) {
		rctx.RenderOptions.CodeSuggestion = &markup.CodeSuggestionAnchor{
			CommitID: lines.CommitID, FilePath: c.TreePath, StartLine: uint64(max(lines.Start, -lines.Start)), EndLine: uint64(max(lines.End, -lines.End)),
		}
	}
	c.RenderedContent, err = markdown.RenderString(rctx, c.Content)
	c.SuggestedCode = rctx.CodeSuggestions
	return err
}
