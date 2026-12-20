// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package uinotification

import (
	"context"

	activities_model "gitea.dev/models/activities"
	issues_model "gitea.dev/models/issues"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	notify_service "gitea.dev/services/notify"
)

func (ns *notificationService) CreateCommitComment(ctx context.Context, doer *user_model.User, repo *repo_model.Repository,
	commitSHA string, comment *issues_model.Comment, mentions []*user_model.User,
) {
	if repo == nil || doer == nil || comment == nil {
		return
	}

	recipientIDs := collectCommitCommentRecipientIDs(ctx, doer, repo, commitSHA, mentions)
	if len(recipientIDs) == 0 {
		return
	}

	notifiedIDs, err := activities_model.CreateOrUpdateCommitCommentNotifications(ctx, repo, commitSHA, comment.ID, doer.ID, recipientIDs)
	if err != nil {
		log.Error("CreateOrUpdateCommitCommentNotifications(repo=%d, sha=%s): %v", repo.ID, commitSHA, err)
		return
	}
	for _, userID := range notifiedIDs {
		notify_service.NotificationCountChange(ctx, userID)
	}
}

func collectCommitCommentRecipientIDs(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, commitSHA string, mentions []*user_model.User) []int64 {
	candidateIDs := make(container.Set[int64])
	mentionedIDs := make(container.Set[int64])

	for _, u := range mentions {
		if u != nil && u.ID > 0 && u.ID != doer.ID {
			candidateIDs.Add(u.ID)
			mentionedIDs.Add(u.ID)
		}
	}

	if posterIDs, err := issues_model.FindCommitCommentPosterIDs(ctx, repo.ID, commitSHA); err == nil {
		for _, id := range posterIDs {
			if id > 0 && id != doer.ID {
				candidateIDs.Add(id)
			}
		}
	}

	if watches, err := repo_model.GetWatchers(ctx, repo.ID); err == nil {
		for _, w := range watches {
			if w.UserID > 0 && w.UserID != doer.ID {
				candidateIDs.Add(w.UserID)
			}
		}
	}

	if gitRepo, err := git.OpenRepository(ctx, repo); err == nil {
		defer gitRepo.Close()
		if commit, err := gitRepo.GetCommit(ctx, commitSHA); err == nil && commit.Author != nil && commit.Author.Email != "" {
			if author, err := user_model.GetUserByEmail(ctx, commit.Author.Email); err == nil && author.ID != doer.ID {
				candidateIDs.Add(author.ID)
			}
		}
	}

	if ignorers, err := repo_model.GetRepoIgnorersIDs(ctx, repo.ID); err == nil {
		for _, id := range ignorers {
			if !mentionedIDs.Contains(id) {
				candidateIDs.Remove(id)
			}
		}
	}

	if len(candidateIDs) == 0 {
		return nil
	}

	users, err := user_model.GetUsersByIDs(ctx, candidateIDs.Values())
	if err != nil {
		log.Error("GetUsersByIDs: %v", err)
		return nil
	}

	allowed := make([]int64, 0, len(users))
	for _, u := range users {
		if !u.IsActive || u.ProhibitLogin {
			continue
		}
		if access_model.CheckRepoUnitUser(ctx, repo, u, unit.TypeCode) {
			allowed = append(allowed, u.ID)
		}
	}
	return allowed
}
