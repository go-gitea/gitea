// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
	"gitea.dev/services/namespace"

	"xorm.io/builder"
)

var ErrRepoGroupUnsupported = util.NewInvalidArgumentErrorf("forks, templates and migrations cannot be created in a group")

// repoInPrivateGroup reads the repository's current group from the database, so a stale copy cannot bypass the check
func repoInPrivateGroup(ctx context.Context, repo *repo_model.Repository) (bool, error) {
	var groupID int64
	if _, err := db.GetEngine(ctx).Table("repository").Where("id = ?", repo.ID).Cols("group_id").Get(&groupID); err != nil || groupID == 0 {
		return false, err
	}
	tree, err := organization.LoadGroupTree(ctx, repo.OwnerID)
	if err != nil {
		return false, err
	}
	return namespace.InPrivateGroup(tree, groupID), nil
}

// CheckRepoPublicAllowed returns namespace.ErrPrivateGroup if the repository is in a private group, read from the database
func CheckRepoPublicAllowed(ctx context.Context, repo *repo_model.Repository) error {
	inPrivate, err := repoInPrivateGroup(ctx, repo)
	if err != nil {
		return err
	} else if inPrivate {
		return namespace.ErrPrivateGroup
	}
	return nil
}

// CanDoerMoveRepositoryToGroup returns whether the doer may move the repository into the group.
// A move changes which teams get access, so it needs the right to change team access, and the right to create repositories in the target.
func CanDoerMoveRepositoryToGroup(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, perm *access_model.Permission, groupID int64) (bool, error) {
	if !access_model.CanDoerManageOrgRepoCollaboratorTeam(ctx, repo, perm) {
		return false, nil
	}
	if doer.IsAdmin {
		return true, nil
	}
	return organization.CanCreateRepoInGroup(ctx, repo.OwnerID, groupID, doer.ID)
}

// MoveRepositoryToGroupAs moves the repository for the doer, whose permission is checked again under the namespace lock,
// as the repository or the groups may have changed while waiting for it
func MoveRepositoryToGroupAs(ctx context.Context, doer *user_model.User, perm *access_model.Permission, repo *repo_model.Repository, groupID int64) error {
	return moveRepositoryToGroup(ctx, repo, groupID, func(ctx context.Context, cur *repo_model.Repository) error { // ctx is the open transaction
		// the request's permission keeps its token restrictions; the fresh one follows team changes made while waiting
		fresh, err := access_model.GetDoerRepoPermission(ctx, cur, doer)
		if err != nil {
			return err
		}
		for _, p := range []*access_model.Permission{perm, &fresh} {
			if allowed, err := CanDoerMoveRepositoryToGroup(ctx, doer, cur, p, groupID); err != nil {
				return err
			} else if !allowed {
				return util.NewPermissionDeniedErrorf("cannot move the repository to this group")
			}
		}
		return nil
	})
}

// MoveRepositoryToGroup places the repository in a group of its owner, or at the top level for group 0, without a permission check
func MoveRepositoryToGroup(ctx context.Context, repo *repo_model.Repository, groupID int64) error {
	return moveRepositoryToGroup(ctx, repo, groupID, nil)
}

func moveRepositoryToGroup(ctx context.Context, repo *repo_model.Repository, groupID int64, authorize func(ctx context.Context, cur *repo_model.Repository) error) error {
	release, err := namespace.Lock(ctx, repo.OwnerID)
	if err != nil {
		return err
	}
	defer release()

	var groupPath string
	err = db.WithTx(ctx, func(ctx context.Context) error {
		cur, err := repo_model.GetRepositoryByID(ctx, repo.ID)
		if err != nil {
			return err
		}
		if cur.GroupID == groupID {
			return nil
		}
		if authorize != nil {
			if err := authorize(ctx, cur); err != nil {
				return err
			}
		}
		tree, err := organization.LoadGroupTree(ctx, cur.OwnerID)
		if err != nil {
			return err
		}
		if groupID != 0 && tree.Get(groupID) == nil {
			return organization.ErrGroupNotExist{OwnerID: cur.OwnerID, ID: groupID}
		}
		if err := namespace.ClaimRepoName(ctx, cur.OwnerID, groupID, cur.Name); err != nil {
			return err
		}
		if namespace.InPrivateGroup(tree, groupID) {
			if err := namespace.CheckReposPrivate(ctx, builder.Eq{"id": cur.ID}); err != nil {
				return err
			}
		}
		groupPath = tree.Path(groupID)
		if err := repo_model.SetRepositoryGroup(ctx, repo, groupID, groupPath); err != nil {
			return err
		}
		return syncGroupScopedTeamsForRepo(ctx, repo)
	})
	if err != nil {
		return err
	}
	audit.Record(ctx, audit_model.RepositoryGroup, repo, "group", groupPath)
	return nil
}

// UpdateRepoUnitsPublicAccess sets the anonymous and everyone access of the repository's units
func UpdateRepoUnitsPublicAccess(ctx context.Context, repo *repo_model.Repository, units []*repo_model.RepoUnit) error {
	release, err := namespace.Lock(ctx, repo.OwnerID) // the private group check must not interleave with a move into a private group
	if err != nil {
		return err
	}
	defer release()
	return db.WithTx(ctx, func(ctx context.Context) error {
		for _, u := range units {
			if u.AnonymousAccessMode > 0 || u.EveryoneAccessMode > 0 {
				if err := CheckRepoPublicAllowed(ctx, repo); err != nil {
					return err
				}
				break
			}
		}
		for _, u := range units {
			u.RepoID = repo.ID
			if err := repo_model.UpdateRepoUnitPublicAccess(ctx, u); err != nil {
				return err
			}
		}
		return nil
	})
}
