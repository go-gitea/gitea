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
	repo_service "gitea.dev/services/repository"
)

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
		for _, pair := range [2][2]*user_model.User{{blocker, blockee}, {blockee, blocker}} {
			u1, u2 := pair[0], pair[1]
			// unfollow each other
			if err := user_model.UnfollowUser(ctx, u1.ID, u2.ID); err != nil {
				return err
			}
			// unstar each other
			if err := unstarRepos(ctx, u1, u2); err != nil {
				return err
			}
			// unwatch each others repositories
			if err := unwatchRepos(ctx, u1, u2); err != nil {
				return err
			}
			// unassign each other from issues
			if err := unassignIssues(ctx, u1, u2); err != nil {
				return err
			}
			// remove each other from repository collaborations
			if err := removeCollaborations(ctx, u1, u2); err != nil {
				return err
			}
			// cancel each other repository transfers
			if err := cancelRepositoryTransfers(ctx, doer, u1, u2); err != nil {
				return err
			}
		}

		return db.Insert(ctx, &user_model.Blocking{
			BlockerID: blocker.ID,
			BlockeeID: blockee.ID,
			Note:      note,
		})
	})
}

func unlinkPaged[T any](fetch func(opts db.ListOptions) ([]T, error), apply func(T) error) error {
	opts := db.ListOptions{Page: 1, PageSize: 25}
	for {
		items, err := fetch(opts)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			return nil
		}
		for _, item := range items {
			if err := apply(item); err != nil {
				return err
			}
		}
		opts.Page++
	}
}

func unstarRepos(ctx context.Context, starrer, repoOwner *user_model.User) error {
	return unlinkPaged(
		func(listOpts db.ListOptions) ([]*repo_model.Repository, error) {
			return repo_model.GetStarredRepos(ctx, &repo_model.StarredReposOptions{
				ListOptions: listOpts,
				StarrerID:   starrer.ID,
				RepoOwnerID: repoOwner.ID,
			})
		},
		func(repo *repo_model.Repository) error {
			return repo_model.StarRepo(ctx, starrer, repo, false)
		},
	)
}

func unwatchRepos(ctx context.Context, watcher, repoOwner *user_model.User) error {
	return unlinkPaged(
		func(listOpts db.ListOptions) ([]*repo_model.Repository, error) {
			repos, _, err := repo_model.GetWatchedRepos(ctx, &repo_model.WatchedReposOptions{
				ListOptions: listOpts,
				WatcherID:   watcher.ID,
				RepoOwnerID: repoOwner.ID,
			})
			return repos, err
		},
		func(repo *repo_model.Repository) error {
			return repo_model.WatchRepoAuto(ctx, watcher, repo, false)
		},
	)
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
	return unlinkPaged(
		func(listOpts db.ListOptions) ([]*issues_model.Issue, error) {
			issues, _, err := issues_model.GetAssignedIssues(ctx, &issues_model.AssignedIssuesOptions{
				ListOptions: listOpts,
				AssigneeID:  assignee.ID,
				RepoOwnerID: repoOwner.ID,
			})
			return issues, err
		},
		func(issue *issues_model.Issue) error {
			if err := issue.LoadAssignees(ctx); err != nil {
				return err
			}
			_, _, err := issues_model.ToggleIssueAssignee(ctx, issue, assignee, assignee.ID)
			return err
		},
	)
}

func removeCollaborations(ctx context.Context, repoOwner, collaborator *user_model.User) error {
	return unlinkPaged(
		func(listOpts db.ListOptions) ([]*repo_model.Collaborator, error) {
			collaborations, _, err := repo_model.GetCollaborators(ctx, &repo_model.FindCollaborationOptions{
				ListOptions:    listOpts,
				CollaboratorID: collaborator.ID,
				RepoOwnerID:    repoOwner.ID,
			})
			return collaborations, err
		},
		func(collaboration *repo_model.Collaborator) error {
			repo, err := repo_model.GetRepositoryByID(ctx, collaboration.Collaboration.RepoID)
			if err != nil {
				return err
			}
			return repo_service.DeleteCollaboration(ctx, repo, collaborator)
		},
	)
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
