// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package structs

import (
	"time"
)

// ReviewStateType review state type
//
// swagger:enum ReviewStateType
type ReviewStateType string

const (
	// ReviewStateApproved pr is approved
	ReviewStateApproved ReviewStateType = "APPROVED"
	// ReviewStatePending pr state is pending
	ReviewStatePending ReviewStateType = "PENDING"
	// ReviewStateComment is a comment review
	ReviewStateComment ReviewStateType = "COMMENT"
	// ReviewStateRequestChanges changes for pr are requested
	ReviewStateRequestChanges ReviewStateType = "REQUEST_CHANGES"
	// ReviewStateRequestReview review is requested from user
	ReviewStateRequestReview ReviewStateType = "REQUEST_REVIEW"
)

// ReviewStateUnknown is an internal sentinel for unknown review state, not a valid API value.
const ReviewStateUnknown = ""

// DiffSide is the side of a diff in split view
//
// swagger:enum DiffSide
type DiffSide string

const (
	// DiffSideLeft are deleted lines and the unchanged lines before them
	DiffSideLeft DiffSide = "LEFT"
	// DiffSideRight are added and unchanged lines
	DiffSideRight DiffSide = "RIGHT"
)

// PullReview represents a pull request review
type PullReview struct {
	ID                int64           `json:"id"`
	Reviewer          *User           `json:"user"`
	ReviewerTeam      *Team           `json:"team"`
	State             ReviewStateType `json:"state"`
	Body              string          `json:"body"`
	CommitID          string          `json:"commit_id"`
	Stale             bool            `json:"stale"`
	Official          bool            `json:"official"`
	Dismissed         bool            `json:"dismissed"`
	CodeCommentsCount int             `json:"comments_count"`
	// swagger:strfmt date-time
	Submitted time.Time `json:"submitted_at"`
	// swagger:strfmt date-time
	Updated time.Time `json:"updated_at"`

	// HTMLURL is the web URL for viewing the review
	HTMLURL string `json:"html_url"`
	// HTMLPullURL is the web URL for the pull request
	HTMLPullURL string `json:"pull_request_url"`
}

// PullReviewComment represents a comment on a pull request review
type PullReviewComment struct {
	ID       int64  `json:"id"`
	Body     string `json:"body"`
	Poster   *User  `json:"user"`
	Resolver *User  `json:"resolver"`
	ReviewID int64  `json:"pull_request_review_id"`

	// swagger:strfmt date-time
	Created time.Time `json:"created_at"`
	// swagger:strfmt date-time
	Updated time.Time `json:"updated_at"`

	Path     string `json:"path"`
	CommitID string `json:"commit_id"`
	// the pull request head the comment was written on
	OrigCommitID string `json:"original_commit_id"`
	DiffHunk     string `json:"diff_hunk"`
	// the line if it is on the right side, otherwise 0
	LineNum uint64 `json:"position"`
	// the line if it is on the left side, otherwise 0
	OldLineNum uint64 `json:"original_position"`

	// the last commented line in the current diff, null if the comment is outdated
	Line *uint64  `json:"line"`
	Side DiffSide `json:"side"`
	// the first line of a multi-line comment, null for a single line or if the comment is outdated
	StartLine *uint64 `json:"start_line"`
	// null for a single line
	StartSide *DiffSide `json:"start_side"`
	// the last line the comment was written on
	OriginalLine uint64 `json:"original_line"`
	// the first line a multi-line comment was written on, null for a single line
	OriginalStartLine *uint64 `json:"original_start_line"`
	// the comment that started the conversation, only set on replies
	InReplyToID int64 `json:"in_reply_to_id,omitzero"`

	HTMLURL     string `json:"html_url"`
	HTMLPullURL string `json:"pull_request_url"`
}

// CreatePullReviewOptions are options to create a pull request review
type CreatePullReviewOptions struct {
	// REQUEST_REVIEW is only a review state and is not accepted here
	Event    ReviewStateType           `json:"event"`
	Body     string                    `json:"body"`
	CommitID string                    `json:"commit_id"`
	Comments []CreatePullReviewComment `json:"comments"`
}

// CreatePullReviewComment represent a review comment for creation api
type CreatePullReviewComment struct {
	// the tree path
	// required: true
	Path string `json:"path"`
	Body string `json:"body"`
	// the line to comment on, or the last one of a multi-line comment
	Line uint32 `json:"line"`
	// defaults to RIGHT
	Side DiffSide `json:"side" binding:"In(LEFT,RIGHT)"`
	// the first line of a multi-line comment
	StartLine uint32 `json:"start_line"`
	// defaults to side
	StartSide DiffSide `json:"start_side" binding:"In(LEFT,RIGHT)"`
	// alternative to line on the left side
	OldLineNum int64 `json:"old_position"`
	// alternative to line on the right side
	NewLineNum int64 `json:"new_position"`
}

// CreatePullReviewCommentReplyOptions are options to reply to a pull request review comment
type CreatePullReviewCommentReplyOptions struct {
	Body string `json:"body" binding:"Required"`
}

// SubmitPullReviewOptions are options to submit a pending pull request review
type SubmitPullReviewOptions struct {
	// REQUEST_REVIEW is only a review state and is not accepted here
	Event ReviewStateType `json:"event"`
	Body  string          `json:"body"`
}

// UpdatePullReviewOptions are options to update the body of a submitted pull request review
type UpdatePullReviewOptions struct {
	// required: true
	Body string `json:"body" binding:"Required"`
}

// DismissPullReviewOptions are options to dismiss a pull request review
type DismissPullReviewOptions struct {
	Message string `json:"message"`
	Priors  bool   `json:"priors"`
}

// PullReviewRequestOptions are options to add or remove pull request review requests
type PullReviewRequestOptions struct {
	Reviewers     []string `json:"reviewers"`
	TeamReviewers []string `json:"team_reviewers"`
}
