// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package uinotification

import (
	"context"
	"slices"
	"strings"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/util"
)

func notifyRepoTransfer(ctx context.Context, opts notificationOpts) ([]int64, error) {
	repo, err := repo_model.GetRepositoryByID(ctx, opts.RepoID)
	if err != nil {
		return nil, err
	}
	transfer, err := repo_model.GetPendingRepositoryTransfer(ctx, repo)
	if err != nil {
		return nil, err
	}
	if err := transfer.LoadRecipient(ctx); err != nil {
		return nil, err
	}

	recipients := []*user_model.User{transfer.Recipient}
	if transfer.Recipient.IsOrganization() {
		users, err := organization.GetUsersWhoCanCreateOrgRepo(ctx, transfer.RecipientID)
		if err != nil {
			return nil, err
		}
		recipients = recipients[:0]
		for _, user := range users {
			recipients = append(recipients, user)
		}
	}
	return notifyUsers(ctx, recipients, activities_model.Notification{
		Source:    activities_model.NotificationSourceRepository,
		RepoID:    repo.ID,
		UpdatedBy: opts.NotificationAuthorID,
	})
}

func notifyCommitMention(ctx context.Context, opts notificationOpts) ([]int64, error) {
	repo, err := repo_model.GetRepositoryByID(ctx, opts.RepoID)
	if err != nil {
		return nil, err
	}
	_, pusher, err := user_model.GetPossibleUserByID(ctx, opts.NotificationAuthorID)
	if err != nil {
		return nil, err
	}

	names := make(container.Set[string], len(opts.Mentions))
	for _, name := range opts.Mentions {
		names.Add(strings.ToLower(name))
	}
	users, err := user_model.GetMentionableUsersByNames(ctx, names.Values())
	if err != nil {
		return nil, err
	}
	users = slices.DeleteFunc(users, func(user *user_model.User) bool {
		return user.ID == pusher.ID || user_model.IsUserBlockedBy(ctx, pusher, user.ID)
	})

	recipients, err := filterRecipients(ctx, repo, users, unit.TypeCode)
	if err != nil {
		return nil, err
	}
	return notifyUsers(ctx, recipients, activities_model.Notification{
		Source:     activities_model.NotificationSourceCommit,
		RepoID:     repo.ID,
		SubjectRef: opts.CommitID,
		Title:      opts.CommitTitle,
		UpdatedBy:  opts.NotificationAuthorID,
	})
}

func notifyRelease(ctx context.Context, opts notificationOpts) ([]int64, error) {
	rel, err := repo_model.GetReleaseByID(ctx, opts.ReleaseID)
	if err != nil {
		return nil, err
	}
	if rel.IsDraft || rel.IsTag { // it was withdrawn in the meantime
		return nil, nil
	}
	if err := rel.LoadRepo(ctx); err != nil {
		return nil, err
	}

	watcherIDs, err := repo_model.GetRepoWatchersIDs(ctx, rel.RepoID, repo_model.WatchReleases)
	if err != nil {
		return nil, err
	}
	var watchers []*user_model.User
	if err := db.QueryAndProcessByChunk(watcherIDs, func(ids []int64) ([]*user_model.User, error) {
		return user_model.GetUsersByIDs(ctx, ids)
	}, func(user *user_model.User) error {
		if user.ID != opts.NotificationAuthorID {
			watchers = append(watchers, user)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	recipients, err := filterRecipients(ctx, rel.Repo, watchers, unit.TypeReleases)
	if err != nil {
		return nil, err
	}
	return notifyUsers(ctx, recipients, activities_model.Notification{
		Source:    activities_model.NotificationSourceRelease,
		RepoID:    rel.RepoID,
		SubjectID: rel.ID,
		Title:     util.IfZero(rel.Title, rel.TagName),
		UpdatedBy: opts.NotificationAuthorID,
	})
}

// filterRecipients drops the users who muted the repository, are blocked by its owner or can not read the unit
func filterRecipients(ctx context.Context, repo *repo_model.Repository, users []*user_model.User, unitType unit.Type) ([]*user_model.User, error) {
	ignorers, err := repo_model.GetRepoIgnorersIDs(ctx, repo.ID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(users, func(user *user_model.User) bool {
		return slices.Contains(ignorers, user.ID) ||
			user_model.IsUserBlockedBy(ctx, user, repo.OwnerID) ||
			!access_model.CheckRepoUnitUser(ctx, repo, user, unitType)
	}), nil
}

// notifyUsers returns the IDs of the users whose unread count changed
func notifyUsers(ctx context.Context, users []*user_model.User, template activities_model.Notification) ([]int64, error) {
	changedIDs := make([]int64, 0, len(users))
	for _, user := range users {
		notification := template
		notification.UserID = user.ID
		changed, err := activities_model.CreateOrReopenNotification(ctx, &notification)
		if err != nil {
			return changedIDs, err
		}
		if changed {
			changedIDs = append(changedIDs, user.ID)
		}
	}
	return changedIDs, nil
}
