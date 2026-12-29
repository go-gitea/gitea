// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"context"

	"gitea.dev/modelmigration/base"
	"gitea.dev/modules/timeutil"

	"xorm.io/xorm"
	"xorm.io/xorm/schemas"
)

const (
	notificationSourceIssueV396       = 1
	notificationSourcePullRequestV396 = 2
	notificationSourceCommitV396      = 3
)

const (
	notificationStatusUnreadV396 = 1
	notificationStatusPinnedV396 = 3
)

type notificationV396 struct {
	ID     int64 `xorm:"pk autoincr"`
	UserID int64 `xorm:"NOT NULL"`
	RepoID int64 `xorm:"NOT NULL"`

	Status uint8 `xorm:"SMALLINT NOT NULL"`
	Source uint8 `xorm:"SMALLINT NOT NULL"`

	SubjectID  int64  `xorm:"NOT NULL DEFAULT 0"`
	SubjectRef string `xorm:"VARCHAR(64) NOT NULL DEFAULT ''"`
	Title      string `xorm:"VARCHAR(255) NOT NULL DEFAULT ''"`

	CommentID int64
	UpdatedBy int64 `xorm:"NOT NULL"`

	CreatedUnix timeutil.TimeStamp `xorm:"created NOT NULL"`
	UpdatedUnix timeutil.TimeStamp `xorm:"updated NOT NULL"`
}

func (n *notificationV396) TableName() string {
	return "notification"
}

// TableIndices implements xorm's TableIndices interface
func (n *notificationV396) TableIndices() []*schemas.Index {
	indices := make([]*schemas.Index, 0, 7)

	usuuIndex := schemas.NewIndex("u_s_uu", schemas.IndexType)
	usuuIndex.AddColumn("user_id", "status", "updated_unix")
	indices = append(indices, usuuIndex)

	userIDIndex := schemas.NewIndex("idx_notification_user_id", schemas.IndexType)
	userIDIndex.AddColumn("user_id")
	indices = append(indices, userIDIndex)

	repoIDIndex := schemas.NewIndex("idx_notification_repo_id", schemas.IndexType)
	repoIDIndex.AddColumn("repo_id")
	indices = append(indices, repoIDIndex)

	statusIndex := schemas.NewIndex("idx_notification_status", schemas.IndexType)
	statusIndex.AddColumn("status")
	indices = append(indices, statusIndex)

	updatedByIndex := schemas.NewIndex("idx_notification_updated_by", schemas.IndexType)
	updatedByIndex.AddColumn("updated_by")
	indices = append(indices, updatedByIndex)

	subjectIndex := schemas.NewIndex("idx_notification_subject", schemas.IndexType)
	subjectIndex.AddColumn("source", "subject_id")
	indices = append(indices, subjectIndex)

	uniqueSubject := schemas.NewIndex("unique_notification_subject", schemas.UniqueType)
	uniqueSubject.AddColumn("user_id", "repo_id", "source", "subject_id", "subject_ref")
	indices = append(indices, uniqueSubject)

	return indices
}

// AddNotificationSubjectIdentity replaces the subject columns of each source by (source, subject_id, subject_ref)
func AddNotificationSubjectIdentity(ctx context.Context, x base.EngineMigration) error {
	// the column is already gone if an earlier run was interrupted after dropping it
	hasLegacyColumns, err := x.Dialect().IsColumnExist(x.DB(), ctx, "notification", "issue_id")
	if err != nil {
		return err
	}
	if hasLegacyColumns {
		if err := migrateNotificationSubjectsV396(x); err != nil {
			return err
		}
		// it also drops the legacy indices, MySQL can not drop the columns before
		if err := x.Sync(new(notificationV396)); err != nil {
			return err
		}
		if err := base.EngineTransaction(x, func(sess base.Session) error {
			return base.DropTableColumns(sess, "notification", "issue_id", "commit_id")
		}); err != nil {
			return err
		}
	}
	// SQLite loses all indices when dropping columns
	return x.Sync(new(notificationV396))
}

func migrateNotificationSubjectsV396(x base.EngineMigration) error {
	type notification struct {
		SubjectID  int64  `xorm:"NOT NULL DEFAULT 0"`
		SubjectRef string `xorm:"VARCHAR(64) NOT NULL DEFAULT ''"`
		Title      string `xorm:"VARCHAR(255) NOT NULL DEFAULT ''"` // stays empty, it is only needed when the subject is gone
	}
	if _, err := x.SyncWithOptions(xorm.SyncOptions{IgnoreDropIndices: true}, new(notification)); err != nil {
		return err
	}

	if _, err := x.Exec("UPDATE notification SET subject_id = issue_id WHERE source IN (?, ?)", notificationSourceIssueV396, notificationSourcePullRequestV396); err != nil {
		return err
	}
	if _, err := x.Exec("UPDATE notification SET subject_ref = commit_id WHERE source = ? AND commit_id IS NOT NULL", notificationSourceCommitV396); err != nil {
		return err
	}
	return dedupeNotificationsV396(x)
}

// dedupeNotificationsV396 keeps the latest notification of each subject
func dedupeNotificationsV396(x base.EngineMigration) error {
	var duplicates []*notificationV396
	if err := x.Select("user_id, repo_id, source, subject_id, subject_ref").
		Table("notification").
		GroupBy("user_id, repo_id, source, subject_id, subject_ref").
		Having("count(*) > 1").
		Find(&duplicates); err != nil {
		return err
	}

	for _, duplicate := range duplicates {
		var rows []*notificationV396
		if err := x.Where("user_id = ?", duplicate.UserID).
			And("repo_id = ?", duplicate.RepoID).
			And("source = ?", duplicate.Source).
			And("subject_id = ?", duplicate.SubjectID).
			And("subject_ref = ?", duplicate.SubjectRef).
			Desc("updated_unix", "id").
			Find(&rows); err != nil {
			return err
		}

		status := rows[0].Status // pinned wins over unread, unread wins over read
		ids := make([]int64, 0, len(rows)-1)
		for _, row := range rows[1:] {
			ids = append(ids, row.ID)
			if row.Status == notificationStatusPinnedV396 || (row.Status == notificationStatusUnreadV396 && status != notificationStatusPinnedV396) {
				status = row.Status
			}
		}
		if _, err := x.Exec("UPDATE notification SET status = ? WHERE id = ?", status, rows[0].ID); err != nil {
			return err
		}
		if _, err := x.In("id", ids).Delete(new(notificationV396)); err != nil {
			return err
		}
	}
	return nil
}
