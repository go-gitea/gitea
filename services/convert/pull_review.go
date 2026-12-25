// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"context"
	"strings"
	"unicode/utf8"

	issues_model "gitea.dev/models/issues"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/charset"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
)

// ToPullReview convert a review to api format
func ToPullReview(ctx context.Context, r *issues_model.Review, doer *user_model.User) (*api.PullReview, error) {
	if err := r.LoadAttributes(ctx); err != nil {
		if !user_model.IsErrUserNotExist(err) {
			return nil, err
		}
		r.Reviewer = user_model.NewGhostUser()
	}

	result := &api.PullReview{
		ID:                r.ID,
		Reviewer:          ToAuthor(ctx, r.Reviewer, r.OriginalAuthor, doer),
		State:             api.ReviewStateUnknown,
		Body:              r.Content,
		CommitID:          r.CommitID,
		Stale:             r.Stale,
		Official:          r.Official,
		Dismissed:         r.Dismissed,
		CodeCommentsCount: r.GetCodeCommentsCount(ctx),
		Submitted:         r.CreatedUnix.AsTime(),
		Updated:           r.UpdatedUnix.AsTime(),
		HTMLURL:           r.HTMLURL(ctx),
		HTMLPullURL:       r.Issue.HTMLURL(ctx),
	}

	if r.ReviewerTeam != nil {
		var err error
		result.ReviewerTeam, err = ToTeam(ctx, r.ReviewerTeam)
		if err != nil {
			return nil, err
		}
	}

	switch r.Type {
	case issues_model.ReviewTypeApprove:
		result.State = api.ReviewStateApproved
	case issues_model.ReviewTypeReject:
		result.State = api.ReviewStateRequestChanges
	case issues_model.ReviewTypeComment:
		result.State = api.ReviewStateComment
	case issues_model.ReviewTypePending:
		result.State = api.ReviewStatePending
	case issues_model.ReviewTypeRequest:
		result.State = api.ReviewStateRequestReview
	}

	return result, nil
}

// ToPullReviewList convert a list of review to it's api format
func ToPullReviewList(ctx context.Context, rl []*issues_model.Review, doer *user_model.User) ([]*api.PullReview, error) {
	result := make([]*api.PullReview, 0, len(rl))
	for i := range rl {
		// show pending reviews only for the user who created them
		if rl[i].Type == issues_model.ReviewTypePending && (doer == nil || (!doer.IsAdmin && doer.ID != rl[i].ReviewerID)) {
			continue
		}
		r, err := ToPullReview(ctx, rl[i], doer)
		if err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, nil
}

// ToPullReviewCommentList convert the code comments of a pull request to api format
func ToPullReviewCommentList(ctx context.Context, issue *issues_model.Issue, comments issues_model.CommentList, doer *user_model.User) ([]*api.PullReviewComment, error) {
	if err := comments.LoadPosters(ctx); err != nil {
		return nil, err
	}
	if err := comments.LoadResolveDoers(ctx); err != nil {
		return nil, err
	}
	if err := comments.LoadReviews(ctx); err != nil {
		return nil, err
	}

	apiComments := make([]*api.PullReviewComment, len(comments))
	for i, comment := range comments {
		comment.Issue = issue
		apiComments[i] = ToPullReviewComment(ctx, comment, doer)
	}
	return apiComments, nil
}

func toDiffLine(line int64) (uint64, api.DiffSide) {
	if line < 0 {
		return uint64(-line), api.DiffSideLeft
	}
	return uint64(line), api.DiffSideRight
}

// ToPullReviewComment convert a single code review comment to api format
func ToPullReviewComment(ctx context.Context, comment *issues_model.Comment, doer *user_model.User) *api.PullReviewComment {
	lines, original := comment.CodeLines(), comment.OriginalCodeLines()
	line, side := toDiffLine(lines.End)
	apiComment := &api.PullReviewComment{
		ID:           comment.ID,
		Body:         comment.Content,
		Poster:       ToAuthor(ctx, comment.Poster, comment.OriginalAuthor, doer),
		Resolver:     ToUser(ctx, comment.ResolveDoer, doer),
		ReviewID:     comment.ReviewID,
		Created:      comment.CreatedUnix.AsTime(),
		Updated:      comment.UpdatedUnix.AsTime(),
		Path:         comment.TreePath,
		CommitID:     comment.CommitSHA,
		OrigCommitID: util.Iif(side == api.DiffSideLeft, comment.CommitSHA, original.CommitID),
		DiffHunk:     patch2diff(comment.Patch),
		HTMLURL:      comment.HTMLURL(ctx),
		HTMLPullURL:  comment.Issue.HTMLURL(ctx),
		LineNum:      uint64(max(lines.End, 0)),
		OldLineNum:   uint64(max(-lines.End, 0)),
		Side:         side,
		OriginalLine: uint64(max(original.End, -original.End)),
	}

	if !comment.Invalidated && line != 0 {
		apiComment.Line = &line
	}
	if lines.Start != lines.End {
		startLine, startSide := toDiffLine(lines.Start)
		apiComment.StartSide, apiComment.OriginalStartLine = &startSide, new(uint64(max(original.Start, -original.Start)))
		if !comment.Invalidated {
			apiComment.StartLine = &startLine
		}
	}
	if comment.CommentMetaData != nil {
		apiComment.InReplyToID = comment.CommentMetaData.CodeThreadID
	}

	return apiComment
}

func patch2diff(patch string) string {
	idx := strings.Index(patch, "\n@@")
	if idx == -1 {
		return ""
	}
	diffContent := patch[idx+1:]
	// Although there might be an edge case that deleted lines and added lines are in different encodings,
	// it's not worth to make things more complicated at the moment, and most code in modern codebases should be written in UTF-8.
	hunk := charset.ToUTF8(util.UnsafeStringToBytes(diffContent), charset.ConvertOpts{ErrorReplacement: []byte(string(utf8.RuneError))})
	return util.UnsafeBytesToString(hunk)
}
