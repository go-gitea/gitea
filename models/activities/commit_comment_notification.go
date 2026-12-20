// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package activities

import (
	"context"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"

	"xorm.io/builder"
)

// CreateOrUpdateCommitCommentNotifications creates or updates unread UI notifications for a commit comment.
func CreateOrUpdateCommitCommentNotifications(ctx context.Context, repo *repo_model.Repository, commitSHA string, commentID, authorID int64, recipientIDs []int64) ([]int64, error) {
	if len(recipientIDs) == 0 {
		return nil, nil
	}

	var notifiedIDs []int64
	err := db.WithTx(ctx, func(ctx context.Context) error {
		e := db.GetEngine(ctx)
		seen := make(map[int64]struct{}, len(recipientIDs))
		for _, userID := range recipientIDs {
			if userID <= 0 || userID == authorID {
				continue
			}
			if _, ok := seen[userID]; ok {
				continue
			}
			seen[userID] = struct{}{}

			var existing Notification
			has, err := e.Where(builder.Eq{
				"user_id":   userID,
				"repo_id":   repo.ID,
				"source":    NotificationSourceCommit,
				"commit_id": commitSHA,
			}).Get(&existing)
			if err != nil {
				return err
			}

			if has {
				existing.Status = NotificationStatusUnread
				existing.CommentID = commentID
				existing.UpdatedBy = authorID
				if _, err := e.ID(existing.ID).Cols("status", "comment_id", "updated_by", "updated_unix").Update(&existing); err != nil {
					return err
				}
			} else {
				notif := &Notification{
					UserID:    userID,
					RepoID:    repo.ID,
					Status:    NotificationStatusUnread,
					Source:    NotificationSourceCommit,
					IssueID:   0,
					CommitID:  commitSHA,
					CommentID: commentID,
					UpdatedBy: authorID,
				}
				if _, err := e.Insert(notif); err != nil {
					return err
				}
			}
			notifiedIDs = append(notifiedIDs, userID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return notifiedIDs, nil
}

// DeleteNotificationsByCommitCommentID removes commit notifications referencing a deleted commit comment.
func DeleteNotificationsByCommitCommentID(ctx context.Context, commentID int64) error {
	_, err := db.GetEngine(ctx).Where(builder.Eq{
		"source":     NotificationSourceCommit,
		"comment_id": commentID,
	}).Delete(new(Notification))
	return err
}
