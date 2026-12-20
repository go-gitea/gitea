// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"errors"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/references"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	notify_service "gitea.dev/services/notify"
)

// ErrCommitCommentsDisabled is returned when commit comments are globally disabled.
var ErrCommitCommentsDisabled = util.NewPermissionDeniedErrorf("commit comments are disabled")

// CreateCommitComment creates a new inline or general commit comment, binds validated attachments,
// resolves @mentions, and triggers email and UI notifications.
func CreateCommitComment(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, commitSHA, treePath string, line int64, content, patch string, attachmentUUIDs []string) (*issues_model.Comment, error) {
	if setting.Repository.DisableCommitComments {
		return nil, ErrCommitCommentsDisabled
	}
	if repo.IsArchived {
		return nil, util.NewPermissionDeniedErrorf("repository is archived")
	}
	if user_model.IsUserBlockedBy(ctx, doer, repo.OwnerID) && !access_model.IsUserRepoAdmin(ctx, repo, doer) {
		return nil, user_model.ErrBlockedUser
	}

	if !setting.Attachment.Enabled {
		attachmentUUIDs = nil
	}
	if content == "" && len(attachmentUUIDs) == 0 {
		return nil, util.NewInvalidArgumentErrorf("comment content or attachment is required")
	}

	var validAttachments []*repo_model.Attachment
	if len(attachmentUUIDs) > 0 {
		attachments, err := repo_model.GetAttachmentsByUUIDs(ctx, attachmentUUIDs)
		if err != nil {
			return nil, err
		}
		for _, attach := range attachments {
			if attach.IsLinked() {
				continue
			}
			if attach.RepoID != 0 && attach.RepoID != repo.ID {
				return nil, util.NewPermissionDeniedErrorf("attachment does not belong to repository")
			}
			if attach.UploaderID != 0 && attach.UploaderID != doer.ID && !access_model.IsUserRepoAdmin(ctx, repo, doer) {
				return nil, util.NewPermissionDeniedErrorf("attachment belongs to another user")
			}
			validAttachments = append(validAttachments, attach)
		}
		if content == "" && len(validAttachments) == 0 {
			return nil, util.NewInvalidArgumentErrorf("comment content or valid attachment is required")
		}
	}

	comment, err := issues_model.CreateCommitComment(ctx, &issues_model.CreateCommitCommentOpts{
		Doer:      doer,
		Repo:      repo,
		CommitSHA: commitSHA,
		TreePath:  treePath,
		Line:      line,
		Content:   content,
		Patch:     patch,
	})
	if err != nil {
		return nil, err
	}

	if len(validAttachments) > 0 {
		err = db.WithTx(ctx, func(ctx context.Context) error {
			for _, attach := range validAttachments {
				attach.RepoID = repo.ID
				attach.IssueID = 0
				attach.CommentID = comment.ID
				if err := repo_model.UpdateAttachmentByUUID(ctx, attach, "repo_id", "issue_id", "comment_id"); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		comment.Attachments = validAttachments
	}

	mentions := resolveCommitCommentMentions(ctx, repo, doer, content)
	notify_service.CreateCommitComment(ctx, doer, repo, commitSHA, comment, mentions)

	return comment, nil
}

// UpdateCommitComment updates an existing commit comment and preserves content history.
func UpdateCommitComment(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, comment *issues_model.Comment, contentVersion int, oldContent string) error {
	if comment.Type != issues_model.CommentTypeCommitComment {
		return util.NewInvalidArgumentErrorf("comment is not a commit comment")
	}
	if repo.IsArchived {
		return util.NewPermissionDeniedErrorf("repository is archived")
	}
	if user_model.IsUserBlockedBy(ctx, doer, repo.OwnerID) && !access_model.IsUserRepoAdmin(ctx, repo, doer) {
		return user_model.ErrBlockedUser
	}

	if err := issues_model.UpdateComment(ctx, comment, contentVersion, doer); err != nil {
		return err
	}
	if comment.Content != oldContent {
		_ = issues_model.SaveIssueContentHistory(ctx, doer.ID, 0, comment.ID, timeutil.TimeStampNow(), comment.Content, false)
	}
	return nil
}

// DeleteCommitComment deletes a commit comment, its attachments, reactions, history, and notifications.
func DeleteCommitComment(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, comment *issues_model.Comment) error {
	if comment.Type != issues_model.CommentTypeCommitComment {
		return util.NewInvalidArgumentErrorf("comment is not a commit comment")
	}
	if err := activities_model.DeleteNotificationsByCommitCommentID(ctx, comment.ID); err != nil {
		return err
	}
	return issues_model.DeleteCommitComment(ctx, repo.ID, comment.ID)
}

func resolveCommitCommentMentions(ctx context.Context, repo *repo_model.Repository, doer *user_model.User, content string) []*user_model.User {
	rawNames := references.FindAllMentionsMarkdown(content)
	if len(rawNames) == 0 {
		return nil
	}
	userIDs, err := user_model.GetRealDoerUserIDsByNames(ctx, rawNames)
	if err != nil || len(userIDs) == 0 {
		return nil
	}
	users, err := user_model.GetUsersByIDs(ctx, userIDs)
	if err != nil {
		return nil
	}
	visible := make([]*user_model.User, 0, len(users))
	for _, u := range users {
		if u.ID == doer.ID || !u.IsActive || u.ProhibitLogin {
			continue
		}
		if access_model.CheckRepoUnitUser(ctx, repo, u, unit.TypeCode) {
			visible = append(visible, u)
		}
	}
	return visible
}

// IsErrCommitCommentsDisabled checks if an error is ErrCommitCommentsDisabled.
func IsErrCommitCommentsDisabled(err error) bool {
	return errors.Is(err, ErrCommitCommentsDisabled)
}
