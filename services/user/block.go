// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"context"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	org_model "gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	repo_service "gitea.dev/services/repository"

	"xorm.io/builder"
)

// GetBlockeeByName returns the same error for hidden and nonexistent users, unless the hidden user is already blocked
func GetBlockeeByName(ctx context.Context, doer, blocker *user_model.User, name string) (*user_model.User, error) {
	blockee, err := user_model.GetUserByName(ctx, name)
	if err != nil {
		return nil, err
	}
	if !user_model.IsUserVisibleToViewer(ctx, blockee, doer) && !user_model.HasBlocking(ctx, blockee.ID, blocker.ID) {
		return nil, user_model.ErrUserNotExist{Name: name}
	}
	return blockee, nil
}

func CanBlockUser(ctx context.Context, doer, blocker, blockee *user_model.User) bool {
	if blocker.ID == blockee.ID {
		return false
	}
	if doer.ID == blockee.ID {
		return false
	}

	if blockee.IsOrganization() {
		return false
	}

	if user_model.IsUserBlockedBy(ctx, blockee, blocker.ID) {
		return false
	}

	if blocker.IsOrganization() {
		org := org_model.OrgFromUser(blocker)
		if isMember, _ := org.IsOrgMember(ctx, blockee.ID); isMember {
			return false
		}
		if isAdmin, _ := org.IsOwnedBy(ctx, doer.ID); !isAdmin && !doer.IsAdmin {
			return false
		}
	} else if !doer.IsAdmin && doer.ID != blocker.ID {
		return false
	}

	return true
}

func CanUnblockUser(ctx context.Context, doer, blocker, blockee *user_model.User) bool {
	if doer.ID == blockee.ID {
		return false
	}

	if !user_model.HasBlocking(ctx, blockee.ID, blocker.ID) {
		return false
	}

	if blocker.IsOrganization() {
		org := org_model.OrgFromUser(blocker)
		if isAdmin, _ := org.IsOwnedBy(ctx, doer.ID); !isAdmin && !doer.IsAdmin {
			return false
		}
	} else if !doer.IsAdmin && doer.ID != blocker.ID {
		return false
	}

	return true
}

func BlockUser(ctx context.Context, doer, blocker, blockee *user_model.User, note string) error {
	if blockee.IsOrganization() {
		return user_model.ErrBlockOrganization
	}

	if !CanBlockUser(ctx, doer, blocker, blockee) {
		return user_model.ErrCanNotBlock
	}

	return db.WithTx(ctx, func(ctx context.Context) error {
		// unfollow each other
		if err := user_model.UnfollowUser(ctx, blocker.ID, blockee.ID); err != nil {
			return err
		}
		if err := user_model.UnfollowUser(ctx, blockee.ID, blocker.ID); err != nil {
			return err
		}

		// unstar each other
		if err := unstarRepos(ctx, blocker, blockee); err != nil {
			return err
		}
		if err := unstarRepos(ctx, blockee, blocker); err != nil {
			return err
		}

		// unwatch each others repositories
		if err := unwatchRepos(ctx, blocker, blockee); err != nil {
			return err
		}
		if err := unwatchRepos(ctx, blockee, blocker); err != nil {
			return err
		}

		// unassign each other from issues
		if err := unassignIssues(ctx, blocker, blockee); err != nil {
			return err
		}
		if err := unassignIssues(ctx, blockee, blocker); err != nil {
			return err
		}

		// remove each other from repository collaborations
		if err := removeCollaborations(ctx, blocker, blockee); err != nil {
			return err
		}
		if err := removeCollaborations(ctx, blockee, blocker); err != nil {
			return err
		}

		// cancel each other repository transfers
		if err := cancelRepositoryTransfers(ctx, doer, blocker, blockee); err != nil {
			return err
		}
		if err := cancelRepositoryTransfers(ctx, doer, blockee, blocker); err != nil {
			return err
		}

		return db.Insert(ctx, &user_model.Blocking{
			BlockerID: blocker.ID,
			BlockeeID: blockee.ID,
			Note:      note,
		})
	})
}

func unstarRepos(ctx context.Context, starrer, repoOwner *user_model.User) error {
	cond := builder.Eq{"owner_id": repoOwner.ID}.And(
		builder.In("id", builder.Select("repo_id").From("star").Where(builder.Eq{"uid": starrer.ID})),
	)
	return db.Iterate(ctx, cond, func(ctx context.Context, repo *repo_model.Repository) error {
		return repo_model.StarRepo(ctx, starrer, repo, false)
	})
}

func unwatchRepos(ctx context.Context, watcher, repoOwner *user_model.User) error {
	cond := builder.Eq{"owner_id": repoOwner.ID}.And(
		builder.In("id", builder.Select("repo_id").From("watch").
			Where(builder.Eq{"user_id": watcher.ID}.And(builder.Neq{"mode": repo_model.WatchModeDont}))),
	)
	return db.Iterate(ctx, cond, func(ctx context.Context, repo *repo_model.Repository) error {
		return repo_model.WatchRepoAuto(ctx, watcher, repo, false)
	})
}

func cancelRepositoryTransfers(ctx context.Context, doer, sender, recipient *user_model.User) error {
	transfers, err := repo_model.GetPendingRepositoryTransfers(ctx, &repo_model.PendingRepositoryTransferOptions{
		SenderID:    sender.ID,
		RecipientID: recipient.ID,
	})
	if err != nil {
		return err
	}

	for _, transfer := range transfers {
		if err := repo_service.CancelRepositoryTransfer(ctx, transfer, doer); err != nil {
			return err
		}
	}

	return nil
}

func unassignIssues(ctx context.Context, assignee, repoOwner *user_model.User) error {
	assignedIssues := (&issues_model.AssignedIssuesOptions{
		AssigneeID:  assignee.ID,
		RepoOwnerID: repoOwner.ID,
	}).ToConds()

	var lastIssueID int64
	for {
		var issues issues_model.IssueList
		if err := db.GetEngine(ctx).Where(assignedIssues.And(builder.Gt{"id": lastIssueID})).
			Asc("id").Limit(setting.Database.IterateBufferSize).Find(&issues); err != nil {
			return err
		}
		if len(issues) == 0 {
			return nil
		}
		if err := issues.LoadAssignees(ctx); err != nil {
			return err
		}
		for _, issue := range issues {
			if _, _, err := issues_model.ToggleIssueAssignee(ctx, issue, assignee, assignee.ID); err != nil {
				return err
			}
		}
		lastIssueID = issues[len(issues)-1].ID
	}
}

func removeCollaborations(ctx context.Context, repoOwner, collaborator *user_model.User) error {
	cond := builder.Eq{"owner_id": repoOwner.ID}.And(
		builder.In("id", builder.Select("repo_id").From("collaboration").Where(builder.Eq{"user_id": collaborator.ID})),
	)
	return db.Iterate(ctx, cond, func(ctx context.Context, repo *repo_model.Repository) error {
		return repo_service.DeleteCollaboration(ctx, repo, collaborator)
	})
}

func UnblockUser(ctx context.Context, doer, blocker, blockee *user_model.User) error {
	if blockee.IsOrganization() {
		return user_model.ErrBlockOrganization
	}

	if !CanUnblockUser(ctx, doer, blocker, blockee) {
		return user_model.ErrCanNotUnblock
	}

	return db.WithTx(ctx, func(ctx context.Context) error {
		block, err := user_model.GetBlocking(ctx, blocker.ID, blockee.ID)
		if err != nil {
			return err
		}
		if block != nil {
			_, err = db.DeleteByID[user_model.Blocking](ctx, block.ID)
			return err
		}
		return nil
	})
}
