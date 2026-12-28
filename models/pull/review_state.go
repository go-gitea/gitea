// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"context"
	"fmt"

	"gitea.dev/models/db"
	"gitea.dev/modules/timeutil"
)

// ViewedState stores for a file in which state it is currently viewed
type ViewedState uint8

const (
	Unviewed   ViewedState = iota
	HasChanged             // cannot be set from the UI/ API, only internally
	Viewed
)

func (viewedState ViewedState) String() string {
	switch viewedState {
	case Unviewed:
		return "unviewed"
	case HasChanged:
		return "has-changed"
	case Viewed:
		return "viewed"
	default:
		return fmt.Sprintf("unknown(value=%d)", viewedState)
	}
}

// ReviewState retains legacy reviews for cleanup. Without a base they cannot identify a reviewed diff.
type ReviewState struct {
	ID           int64                  `xorm:"pk autoincr"`
	UserID       int64                  `xorm:"NOT NULL UNIQUE(pull_commit_user)"`
	PullID       int64                  `xorm:"NOT NULL INDEX UNIQUE(pull_commit_user) DEFAULT 0"` // Which PR was the review on?
	CommitSHA    string                 `xorm:"NOT NULL VARCHAR(64) UNIQUE(pull_commit_user)"`     // Which commit was the head commit for the review?
	UpdatedFiles map[string]ViewedState `xorm:"NOT NULL LONGTEXT JSON"`                            // Stores for each of the changed files of a PR whether they have been viewed, changed since last viewed, or not viewed
	UpdatedUnix  timeutil.TimeStamp     `xorm:"updated"`                                           // Is an accurate indicator of the order of commits as we do not expect it to be possible to make reviews on previous commits
}

func init() {
	db.RegisterModel(new(ReviewState))
	db.RegisterModel(new(ReviewViewedFile))
}

type ReviewViewedFile struct {
	ID          int64              `xorm:"pk autoincr"`
	UserID      int64              `xorm:"NOT NULL UNIQUE(user_pull_diff)"`
	PullID      int64              `xorm:"NOT NULL INDEX UNIQUE(user_pull_diff)"`
	DiffHash    string             `xorm:"VARCHAR(64) NOT NULL UNIQUE(user_pull_diff)"`
	Path        string             `xorm:"TEXT NOT NULL"`
	UpdatedUnix timeutil.TimeStamp `xorm:"updated"`
}

func GetViewedFiles(ctx context.Context, userID, pullID int64) ([]ReviewViewedFile, error) {
	var files []ReviewViewedFile
	err := db.GetEngine(ctx).Where("user_id = ? AND pull_id = ?", userID, pullID).Find(&files)
	return files, err
}

func SetFileViewed(ctx context.Context, file ReviewViewedFile, viewed bool) error {
	if !viewed {
		_, err := db.GetEngine(ctx).Where("user_id = ? AND pull_id = ? AND diff_hash = ?", file.UserID, file.PullID, file.DiffHash).Delete(&ReviewViewedFile{})
		return err
	}
	if err := db.Insert(ctx, &file); err != nil {
		// Another tab may have marked the same diff viewed.
		if exists, _ := db.GetEngine(ctx).Where("user_id = ? AND pull_id = ? AND diff_hash = ?", file.UserID, file.PullID, file.DiffHash).Exist(&ReviewViewedFile{}); !exists {
			return err
		}
	}
	return nil
}
