// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package pull

import (
	"context"
	"fmt"
	"slices"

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

// ReviewState preserves path-based marks from before reviews were keyed by file diff.
type ReviewState struct {
	ID           int64                  `xorm:"pk autoincr"`
	UserID       int64                  `xorm:"NOT NULL UNIQUE(pull_commit_user)"`
	PullID       int64                  `xorm:"NOT NULL INDEX UNIQUE(pull_commit_user) DEFAULT 0"` // Which PR was the review on?
	CommitSHA    string                 `xorm:"NOT NULL VARCHAR(64) UNIQUE(pull_commit_user)"`     // Which commit was the head commit for the review?
	UpdatedFiles map[string]ViewedState `xorm:"NOT NULL LONGTEXT JSON"`                            // Stores for each of the changed files of a PR whether they have been viewed, changed since last viewed, or not viewed
	UpdatedUnix  timeutil.TimeStamp     `xorm:"updated"`
	Migrated     bool                   `xorm:"NOT NULL DEFAULT false"`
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

func GetLegacyReview(ctx context.Context, userID, pullID int64) (*ReviewState, error) {
	var state ReviewState
	found, err := db.GetEngine(ctx).Where("user_id = ? AND pull_id = ? AND migrated = ?", userID, pullID, false).
		Desc("updated_unix", "id").Get(&state)
	if err != nil || !found {
		return nil, err
	}
	return &state, nil
}

func (state *ReviewState) Migrate(ctx context.Context, files []ReviewViewedFile) error {
	return db.WithTx(ctx, func(ctx context.Context) error {
		// Only the latest snapshot is authoritative. Claim all snapshots together across instances.
		n, err := db.GetEngine(ctx).Where("user_id = ? AND pull_id = ? AND migrated = ?", state.UserID, state.PullID, false).
			NoAutoTime().Cols("migrated").Update(&ReviewState{Migrated: true})
		if err != nil || n == 0 || len(files) == 0 {
			return err
		}
		existing, err := GetViewedFiles(ctx, state.UserID, state.PullID)
		if err != nil {
			return err
		}
		if len(existing) != 0 {
			hashes := make(map[string]bool, len(existing))
			for _, file := range existing {
				hashes[file.DiffHash] = true
			}
			files = slices.DeleteFunc(files, func(file ReviewViewedFile) bool { return hashes[file.DiffHash] })
		}
		for batch := range slices.Chunk(files, db.MaxBatchInsertSize(new(ReviewViewedFile))) {
			if _, err := db.GetEngine(ctx).NoAutoTime().Insert(&batch); err != nil {
				return err
			}
		}
		return nil
	})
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
