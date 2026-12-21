// Copyright 2019 The Gitea Authors. All rights reserved.
// Copyright 2018 Jonas Franz. All rights reserved.
// SPDX-License-Identifier: MIT

package migration

import "time"

// Issue is a standard issue information
type Issue struct {
	Number               int64             `json:"number"`
	PosterID             int64             `yaml:"poster_id" json:"poster_id"`
	PosterName           string            `yaml:"poster_name" json:"poster_name"`
	PosterEmail          string            `yaml:"poster_email" json:"poster_email"`
	Title                string            `json:"title"`
	Content              string            `json:"content"`
	Ref                  string            `json:"ref"`
	Milestone            string            `json:"milestone"`
	State                string            `json:"state"` // closed, open
	StateReason          string            `yaml:"state_reason,omitempty" json:"state_reason,omitempty"`
	DuplicateIssueNumber int64             `yaml:"duplicate_issue_number,omitempty" json:"duplicate_issue_number,omitempty"`
	IsLocked             bool              `yaml:"is_locked" json:"is_locked"`
	Created              time.Time         `json:"created"`
	Updated              time.Time         `json:"updated"`
	Closed               *time.Time        `json:"closed"`
	Labels               []*Label          `json:"labels"`
	Reactions            []*Reaction       `json:"reactions"`
	Assignees            []string          `json:"assignees"`
	ForeignIndex         int64             `json:"foreign_id"`
	Context              DownloaderContext `yaml:"-"`
}

// GetExternalName ExternalUserMigrated interface
func (issue *Issue) GetExternalName() string { return issue.PosterName }

// GetExternalID ExternalUserMigrated interface
func (issue *Issue) GetExternalID() int64 { return issue.PosterID }

func (issue *Issue) GetLocalIndex() int64 { return issue.Number }

func (issue *Issue) GetForeignIndex() int64 {
	// see the comment of Reviewable.GetForeignIndex
	// if there is no ForeignIndex, then use LocalIndex
	if issue.ForeignIndex == 0 {
		return issue.Number
	}
	return issue.ForeignIndex
}

func (issue *Issue) GetContext() DownloaderContext { return issue.Context }
