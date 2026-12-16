// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"context"
	"strings"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/services/audit"
	"gitea.dev/services/namespace"
	repo_service "gitea.dev/services/repository"
)

var (
	ErrGroupTooDeep = util.NewInvalidArgumentErrorf("groups cannot be nested deeper than %d levels", organization.GroupMaxDepth)
	ErrGroupCycle   = util.NewInvalidArgumentErrorf("a group cannot be moved into itself or its subgroups")
	// ErrGroupNotAllowed is returned when the doer may not manage the groups a change needs
	ErrGroupNotAllowed  = util.NewPermissionDeniedErrorf("you cannot manage this group")
	ErrGroupNotEmpty    = util.NewInvalidArgumentErrorf("only empty groups can be deleted")
	ErrGroupVisibility  = util.NewInvalidArgumentErrorf("group visibility must be public or private")
	ErrGroupPublicChild = util.NewInvalidArgumentErrorf("a public group cannot be inside a private group")
)

type CreateGroupOptions struct {
	ParentID    int64
	Name        string
	Description string
	Visibility  structs.VisibleType
}

type UpdateGroupOptions struct {
	Name        optional.Option[string]
	Description optional.Option[string]
	Visibility  optional.Option[structs.VisibleType]
}

func checkGroupVisibility(v structs.VisibleType) error {
	if v != structs.VisibleTypePublic && v != structs.VisibleTypePrivate {
		return ErrGroupVisibility
	}
	return nil
}

func recordGroupAudit(ctx context.Context, action audit_model.Action, ownerID int64, metadata ...any) {
	audit.Record(ctx, action, audit.ScopeFromUserID(ctx, ownerID), metadata...)
}

// updateGroupPaths refreshes the cached group path of the repositories in the group and its subgroups
func updateGroupPaths(ctx context.Context, ownerID, groupID int64) error {
	tree, err := organization.LoadGroupTree(ctx, ownerID)
	if err != nil {
		return err
	}
	for _, id := range append([]int64{groupID}, tree.Descendants(groupID)...) {
		if err := repo_model.SetGroupPathOfGroup(ctx, ownerID, id, tree.Path(id)); err != nil {
			return err
		}
	}
	return nil
}

// CreateGroup creates a group in the organization
func CreateGroup(ctx context.Context, org *organization.Organization, opts CreateGroupOptions) (*organization.Group, error) {
	return createGroup(ctx, org, opts, nil)
}

// CreateGroupAs creates the group for the doer, who must manage its parent, checked under the namespace lock
func CreateGroupAs(ctx context.Context, doer *user_model.User, org *organization.Organization, opts CreateGroupOptions) (*organization.Group, error) {
	return createGroup(ctx, org, opts, func(ctx context.Context) error { return requireManageGroup(ctx, doer, org, opts.ParentID) })
}

func createGroup(ctx context.Context, org *organization.Organization, opts CreateGroupOptions, authorize func(ctx context.Context) error) (*organization.Group, error) {
	if err := namespace.ValidateGroupName(opts.Name); err != nil {
		return nil, err
	}
	if err := checkGroupVisibility(opts.Visibility); err != nil {
		return nil, err
	}
	release, err := namespace.Lock(ctx, org.ID)
	if err != nil {
		return nil, err
	}
	defer release()

	group := &organization.Group{
		OwnerID:     org.ID,
		ParentID:    opts.ParentID,
		Name:        opts.Name,
		LowerName:   strings.ToLower(opts.Name),
		Description: opts.Description,
		Visibility:  opts.Visibility,
	}
	err = db.WithTx(ctx, func(ctx context.Context) error {
		if authorize != nil {
			if err := authorize(ctx); err != nil {
				return err
			}
		}
		tree, err := organization.LoadGroupTree(ctx, org.ID)
		if err != nil {
			return err
		}
		if opts.ParentID != 0 {
			if tree.Get(opts.ParentID) == nil {
				return organization.ErrGroupNotExist{OwnerID: org.ID, ID: opts.ParentID}
			}
			if tree.Depth(opts.ParentID)+1 > organization.GroupMaxDepth {
				return ErrGroupTooDeep
			}
			if !group.IsPrivate() && namespace.InPrivateGroup(tree, opts.ParentID) {
				return ErrGroupPublicChild
			}
		}
		if err := namespace.ClaimGroupName(ctx, org.ID, opts.ParentID, opts.Name, 0); err != nil {
			return err
		}
		return db.Insert(ctx, group)
	})
	if err != nil {
		return nil, err
	}
	namespace.ForgetOwner(org.Name)
	recordGroupAudit(ctx, audit_model.OrganizationGroupAdd, org.ID, "group", group.Name)
	return group, nil
}

// UpdateGroup renames the group or changes its description or visibility
func UpdateGroup(ctx context.Context, group *organization.Group, opts UpdateGroupOptions) error {
	return updateGroup(ctx, group, opts, nil)
}

// UpdateGroupAs updates the group for the doer, who must manage it, checked under the namespace lock
func UpdateGroupAs(ctx context.Context, doer *user_model.User, org *organization.Organization, group *organization.Group, opts UpdateGroupOptions) error {
	return updateGroup(ctx, group, opts, func(ctx context.Context) error { return requireManageGroup(ctx, doer, org, group.ID) })
}

func updateGroup(ctx context.Context, group *organization.Group, opts UpdateGroupOptions, authorize func(ctx context.Context) error) error {
	if opts.Name.Has() {
		if err := namespace.ValidateGroupName(opts.Name.Value()); err != nil {
			return err
		}
	}
	if opts.Visibility.Has() {
		if err := checkGroupVisibility(opts.Visibility.Value()); err != nil {
			return err
		}
	}
	release, err := namespace.Lock(ctx, group.OwnerID)
	if err != nil {
		return err
	}
	defer release()

	err = db.WithTx(ctx, func(ctx context.Context) error {
		if authorize != nil {
			if err := authorize(ctx); err != nil {
				return err
			}
		}
		tree, err := organization.LoadGroupTree(ctx, group.OwnerID)
		if err != nil {
			return err
		}
		cur := tree.Get(group.ID)
		if cur == nil {
			return organization.ErrGroupNotExist{OwnerID: group.OwnerID, ID: group.ID}
		}
		*group = *cur

		cols := []string{"description", "visibility"}
		if opts.Visibility.Has() && opts.Visibility.Value() != group.Visibility {
			if err := changeGroupVisibility(ctx, tree, group, opts.Visibility.Value()); err != nil {
				return err
			}
		}
		if opts.Description.Has() {
			group.Description = opts.Description.Value()
		}
		renamed := opts.Name.Has() && opts.Name.Value() != group.Name
		if renamed {
			if err := renameGroup(ctx, group, opts.Name.Value()); err != nil {
				return err
			}
			cols = append(cols, "name", "lower_name")
		}
		if _, err := db.GetEngine(ctx).ID(group.ID).Cols(cols...).Update(group); err != nil {
			return err
		}
		if renamed {
			return updateGroupPaths(ctx, group.OwnerID, group.ID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	recordGroupAudit(ctx, audit_model.OrganizationGroupUpdate, group.OwnerID, "group", group.Name)
	return nil
}

func changeGroupVisibility(ctx context.Context, tree *organization.GroupTree, group *organization.Group, visibility structs.VisibleType) error {
	if visibility == structs.VisibleTypePrivate {
		if err := namespace.CheckSubtreePrivate(ctx, tree, group.ID); err != nil {
			return err
		}
	} else if namespace.InPrivateGroup(tree, group.ParentID) {
		return ErrGroupPublicChild
	}
	group.Visibility = visibility
	return nil
}

func renameGroup(ctx context.Context, group *organization.Group, name string) error {
	if err := namespace.ClaimGroupName(ctx, group.OwnerID, group.ParentID, name, group.ID); err != nil {
		return err
	}
	if !strings.EqualFold(name, group.Name) { // a change of case only keeps the old links working without a redirect
		if err := organization.NewGroupRedirect(ctx, group.OwnerID, group.ParentID, group.Name, group.ID); err != nil {
			return err
		}
	}
	group.Name, group.LowerName = name, strings.ToLower(name)
	return nil
}

// requireManageGroup returns ErrGroupNotAllowed unless the doer manages the group, or the top level for group 0
func requireManageGroup(ctx context.Context, doer *user_model.User, org *organization.Organization, groupID int64) error {
	if ok, err := CanDoerManageGroup(ctx, doer, org, groupID); err != nil {
		return err
	} else if !ok {
		return ErrGroupNotAllowed
	}
	return nil
}

// MoveGroup moves the group with its subgroups and repositories under newParentID, 0 for the top level
func MoveGroup(ctx context.Context, group *organization.Group, newParentID int64) error {
	return moveGroup(ctx, group, newParentID, nil)
}

// MoveGroupAs moves the group for the doer, who must manage its parent and the new parent, checked again under the namespace lock
// as the group may have moved while waiting for it
func MoveGroupAs(ctx context.Context, doer *user_model.User, org *organization.Organization, group *organization.Group, newParentID int64) error {
	return moveGroup(ctx, group, newParentID, func(cur *organization.Group) error {
		for _, id := range []int64{cur.ParentID, newParentID} {
			if ok, err := CanDoerManageGroup(ctx, doer, org, id); err != nil {
				return err
			} else if !ok {
				return ErrGroupNotAllowed
			}
		}
		return nil
	})
}

func moveGroup(ctx context.Context, group *organization.Group, newParentID int64, authorize func(cur *organization.Group) error) error {
	release, err := namespace.Lock(ctx, group.OwnerID)
	if err != nil {
		return err
	}
	defer release()

	var oldPath, newPath string
	err = db.WithTx(ctx, func(ctx context.Context) error {
		tree, err := organization.LoadGroupTree(ctx, group.OwnerID)
		if err != nil {
			return err
		}
		cur := tree.Get(group.ID)
		if cur == nil {
			return organization.ErrGroupNotExist{OwnerID: group.OwnerID, ID: group.ID}
		}
		*group = *cur
		if newParentID == group.ParentID {
			return nil
		}
		if authorize != nil {
			if err := authorize(cur); err != nil {
				return err
			}
		}
		if newParentID != 0 && tree.Get(newParentID) == nil {
			return organization.ErrGroupNotExist{OwnerID: group.OwnerID, ID: newParentID}
		}
		if tree.WouldCycle(group.ID, newParentID) {
			return ErrGroupCycle
		}
		if tree.Depth(newParentID)+tree.Height(group.ID) > organization.GroupMaxDepth {
			return ErrGroupTooDeep
		}
		if !group.IsPrivate() && namespace.InPrivateGroup(tree, newParentID) {
			return ErrGroupPublicChild
		}
		if err := namespace.ClaimGroupName(ctx, group.OwnerID, newParentID, group.Name, group.ID); err != nil {
			return err
		}
		if err := organization.NewGroupRedirect(ctx, group.OwnerID, group.ParentID, group.Name, group.ID); err != nil {
			return err
		}
		oldPath = tree.Path(group.ID)
		group.ParentID = newParentID
		if _, err := db.GetEngine(ctx).ID(group.ID).Cols("parent_id").Update(group); err != nil {
			return err
		}
		if err := updateGroupPaths(ctx, group.OwnerID, group.ID); err != nil {
			return err
		}
		if err := repo_service.SyncGroupScopedTeams(ctx, group.OwnerID, nil); err != nil { // the subtree may now be covered by other teams
			return err
		}
		if tree, err = organization.LoadGroupTree(ctx, group.OwnerID); err != nil {
			return err
		}
		newPath = tree.Path(group.ID)
		return nil
	})
	if err != nil || oldPath == "" {
		return err
	}
	recordGroupAudit(ctx, audit_model.OrganizationGroupMove, group.OwnerID, "previous_group", oldPath, "group", newPath)
	return nil
}

// DeleteGroup deletes the group, which must not contain subgroups or repositories
func DeleteGroup(ctx context.Context, group *organization.Group) error {
	return deleteGroup(ctx, group, nil)
}

// DeleteGroupAs deletes the group for the doer, who must manage it, checked under the namespace lock
func DeleteGroupAs(ctx context.Context, doer *user_model.User, org *organization.Organization, group *organization.Group) error {
	return deleteGroup(ctx, group, func(ctx context.Context) error { return requireManageGroup(ctx, doer, org, group.ID) })
}

func deleteGroup(ctx context.Context, group *organization.Group, authorize func(ctx context.Context) error) error {
	release, err := namespace.Lock(ctx, group.OwnerID)
	if err != nil {
		return err
	}
	defer release()

	err = db.WithTx(ctx, func(ctx context.Context) error {
		if authorize != nil {
			if err := authorize(ctx); err != nil {
				return err
			}
		}
		e := db.GetEngine(ctx)
		if has, err := e.Where("owner_id = ? AND parent_id = ?", group.OwnerID, group.ID).Exist(new(organization.Group)); err != nil {
			return err
		} else if has {
			return ErrGroupNotEmpty
		}
		if has, err := e.Where("owner_id = ? AND group_id = ?", group.OwnerID, group.ID).Exist(new(repo_model.Repository)); err != nil {
			return err
		} else if has {
			return ErrGroupNotEmpty
		}
		if err := organization.DeleteGroupRedirectsTo(ctx, group.ID); err != nil {
			return err
		}
		if err := organization.DeleteTeamGroupsOfGroup(ctx, group.ID); err != nil {
			return err
		}
		if _, err := e.Where("owner_id = ? AND parent_id = ?", group.OwnerID, group.ID).Delete(new(organization.GroupRedirect)); err != nil {
			return err
		}
		_, err := e.ID(group.ID).Delete(new(organization.Group))
		return err
	})
	if err != nil {
		return err
	}
	if owner, err := user_model.GetUserByID(ctx, group.OwnerID); err == nil {
		namespace.ForgetOwner(owner.Name)
	}
	recordGroupAudit(ctx, audit_model.OrganizationGroupRemove, group.OwnerID, "group", group.Name)
	return nil
}
