// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migration

import "time"

// Reviewable can be reviewed
type Reviewable interface {
	GetLocalIndex() int64
	GetContext() DownloaderContext

	// GetForeignIndex presents the foreign index, which could be misused:
	// For example, if there are 2 Gitea sites: site-A exports a dataset, then site-B imports it:
	// * if site-A exports files by using its LocalIndex
	// * from site-A's view, LocalIndex is site-A's IssueIndex while ForeignIndex is site-B's IssueIndex
	// * but from site-B's view, LocalIndex is site-B's IssueIndex while ForeignIndex is site-A's IssueIndex
	//
	// So the exporting/importing must be paired, but the meaning of them looks confusing then:
	// * either site-A and site-B both use LocalIndex during dumping/restoring
	// * or site-A and site-B both use ForeignIndex
	GetForeignIndex() int64
}

// enumerate all review states
const (
	ReviewStatePending          = "PENDING"
	ReviewStateApproved         = "APPROVED"
	ReviewStateChangesRequested = "CHANGES_REQUESTED"
	ReviewStateCommented        = "COMMENTED"
	ReviewStateRequestReview    = "REQUEST_REVIEW"
)

// Review is a standard review information
type Review struct {
	ID           int64
	IssueIndex   int64  `yaml:"issue_index"`
	ReviewerID   int64  `yaml:"reviewer_id"`
	ReviewerName string `yaml:"reviewer_name"`
	Official     bool
	CommitID     string `yaml:"commit_id"`
	Content      string
	CreatedAt    time.Time `yaml:"created_at"`
	State        string
	Dismissed    bool
	Comments     []*ReviewComment
}

// GetExternalName ExternalUserMigrated interface
func (r *Review) GetExternalName() string { return r.ReviewerName }

// GetExternalID ExternalUserMigrated interface
func (r *Review) GetExternalID() int64 { return r.ReviewerID }

// ReviewComment represents a review comment, negative lines are on the old side of the diff
type ReviewComment struct {
	ID                int64
	InReplyTo         int64 `yaml:"in_reply_to"` // an earlier comment of the conversation
	Content           string
	TreePath          string `yaml:"tree_path"`
	DiffHunk          string `yaml:"diff_hunk"`  // around the original line
	StartLine         int    `yaml:"start_line"` // only for multiple lines
	Line              int    // in the current diff, 0 if the source only has the original one
	OriginalStartLine int    `yaml:"original_start_line"`
	OriginalLine      int    `yaml:"original_line"` // in CommitID, 0 if the source only has the current one
	CommitID          string `yaml:"commit_id"`     // the head the comment was written on
	Outdated          bool   // the source says that the original line is gone
	PosterID          int64  `yaml:"poster_id"`
	PosterName        string `yaml:"poster_name"`
	Resolved          bool   // only used on the first comment of a conversation
	Reactions         []*Reaction
	CreatedAt         time.Time `yaml:"created_at"`
	UpdatedAt         time.Time `yaml:"updated_at"`
}

// GetExternalName ExternalUserMigrated interface
func (c *ReviewComment) GetExternalName() string { return c.PosterName }

// GetExternalID ExternalUserMigrated interface
func (c *ReviewComment) GetExternalID() int64 { return c.PosterID }
