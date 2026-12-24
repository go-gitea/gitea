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
func FetchCodeComments(ctx context.Context, issue *Issue, currentUser *user_model.User, showOutdatedComments bool) (CodeComments, error) {
	return fetchCodeCommentsByReview(ctx, issue, currentUser, nil, showOutdatedComments)
}

func fetchCodeCommentsByReview(ctx context.Context, issue *Issue, currentUser *user_model.User, review *Review, showOutdatedComments bool) (CodeComments, error) {
	pathToLineToComment := make(CodeComments)
	if review == nil {
		review = &Review{ID: 0}
	}
	opts := FindCommentsOptions{
		Type:     CommentTypeCode,
		IssueID:  issue.ID,
		ReviewID: review.ID,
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

	if err := comments.loadResolveDoers(ctx); err != nil {
		return nil, err
	}

	if err := comments.loadReactions(ctx, issue.Repo); err != nil {
		return nil, err
	}

	// Find all reviews by ReviewID
	reviews := make(map[int64]*Review)
	ids := make([]int64, 0, len(comments))
	for _, comment := range comments {
		if comment.ReviewID != 0 {
			ids = append(ids, comment.ReviewID)
		}
	}
	if len(ids) > 0 {
		if err := e.In("id", ids).Find(&reviews); err != nil {
			return nil, err
		}
	}

	n := 0
	for _, comment := range comments {
		if re, ok := reviews[comment.ReviewID]; ok && re != nil {
			// If the review is pending only the author can see the comments (except if the review is set)
			if review.ID == 0 && re.Type == ReviewTypePending &&
				(currentUser == nil || currentUser.ID != re.ReviewerID) {
				continue
			}
			comment.Review = re
			comment.Issue = issue
		}
		comments[n] = comment
		n++

		if err := comment.RenderContent(ctx, issue.Repo, true); err != nil {
			return nil, err
		}
	}
	return comments[:n], nil
}

// FetchCodeCommentsByLine fetches the code comments for a given treePath and line number
func FetchCodeCommentsByLine(ctx context.Context, issue *Issue, currentUser *user_model.User, treePath string, line int64, showOutdatedComments bool) (CommentList, error) {
	opts := FindCommentsOptions{
		Type:     CommentTypeCode,
		IssueID:  issue.ID,
		TreePath: treePath,
		Line:     line,
	}
	return findCodeComments(ctx, opts, issue, currentUser, nil, showOutdatedComments)
}

// CodeConversations groups the code comments of a line by conversation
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

// CodeConversation returns the comments that are in the same conversation as the given one
func (comments CommentList) CodeConversation(comment *Comment) CommentList {
	return slices.DeleteFunc(slices.Clone(comments), func(other *Comment) bool {
		return other.CodeThreadID() != comment.CodeThreadID()
	})
}

type CodeSuggestionState struct{ Reason string }

func (c *Comment) CodeSuggestionCommitMessage() string {
	return "Apply suggestion from @" + c.Poster.Name
}

func (c *Comment) RenderContent(ctx context.Context, repo *repo_model.Repository, withSuggestions bool) (err error) {
	rctx := renderhelper.NewRenderContextRepoComment(ctx, repo, renderhelper.RepoCommentOptions{
		FootnoteContextID: strconv.FormatInt(c.ID, 10),
	})
	if startLine, commitID := c.CodeStartLine(), c.CodeCommitID(); withSuggestions && c.Type == CommentTypeCode && startLine > 0 && commitID != "" {
		rctx.RenderOptions.CodeSuggestion = &markup.CodeSuggestionAnchor{
			CommitID: commitID, FilePath: c.TreePath, StartLine: uint64(startLine), EndLine: uint64(c.Line),
		}
	}
	c.RenderedContent, err = markdown.RenderString(rctx, c.Content)
	return err
}

func FindCodeCommentsByIDs(ctx context.Context, issueID int64, ids []int64) (map[int64]*Comment, error) {
	comments := make(map[int64]*Comment, len(ids))
	return comments, db.GetEngine(ctx).In("id", ids).Where(builder.Eq{"issue_id": issueID, "type": CommentTypeCode}).Find(&comments)
}
