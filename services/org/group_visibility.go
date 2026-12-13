// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"context"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/services/namespace"

	"xorm.io/builder"
)

// VisibleGroups returns the IDs of the organization's groups that the doer may see:
// all of them for org owners and site admins, public chains, groups covered by the doer's teams and their subgroups,
// and the groups holding a repository the doer can access, with their ancestors.
func VisibleGroups(ctx context.Context, doer *user_model.User, org *organization.Organization, tree *organization.GroupTree) (container.Set[int64], error) {
	visible := container.Set[int64]{}
	if !organization.HasOrgOrUserVisible(ctx, org.AsUser(), doer) {
		return visible, nil
	}
	all := func() container.Set[int64] {
		for _, g := range tree.Groups() {
			visible.Add(g.ID)
		}
		return visible
	}
	if user_model.DoerIsSiteAdminFullAccess(doer) {
		return all(), nil
	}
	for _, g := range tree.Groups() {
		if !namespace.InPrivateGroup(tree, g.ID) {
			visible.Add(g.ID)
		}
	}
	if !user_model.DoerCanViewPrivate(doer) || len(visible) == len(tree.Groups()) {
		return visible, nil
	}

	teams, err := organization.GetUserOrgTeams(ctx, org.ID, doer.ID)
	if err != nil {
		return nil, err
	}
	for _, t := range teams {
		if t.IsOwnerTeam() || t.IncludesAllRepositories && !doer.IsRestricted { // restricted users only see what holds their repositories
			return all(), nil
		}
		if t.IsGroupScoped && !doer.IsRestricted {
			scope, err := organization.LoadGroupScope(ctx, t, tree)
			if err != nil {
				return nil, err
			}
			for id := range scope {
				visible.Add(id)
			}
		}
	}

	var groupIDs []int64
	err = db.GetEngine(ctx).Table("repository").Distinct("group_id").
		Where(builder.Eq{"owner_id": org.ID}.And(builder.Neq{"group_id": 0})).
		And(repo_model.AccessibleRepositoryCondition(doer, unit.TypeInvalid)).
		Find(&groupIDs)
	if err != nil {
		return nil, err
	}
	for _, id := range groupIDs {
		for _, g := range tree.Ancestors(id) {
			visible.Add(g.ID)
		}
	}
	return visible, nil
}

// IsGroupVisible returns whether the doer may see the group
func IsGroupVisible(ctx context.Context, doer *user_model.User, org *organization.Organization, tree *organization.GroupTree, groupID int64) (bool, error) {
	visible, err := VisibleGroups(ctx, doer, org, tree)
	return visible.Contains(groupID), err
}

// CanDoerManageGroup returns whether the doer may change the group, its subgroups and its settings, or the top level for group 0
func CanDoerManageGroup(ctx context.Context, doer *user_model.User, org *organization.Organization, groupID int64) (bool, error) {
	if doer == nil || !user_model.DoerCanViewPrivate(doer) {
		return false, nil
	}
	if user_model.DoerIsSiteAdminFullAccess(doer) {
		return true, nil
	}
	if doer.IsRestricted { // only as an owner, as restricted users do not see private groups through teams
		return organization.IsOrganizationOwner(ctx, org.ID, doer.ID)
	}
	return organization.CanManageGroup(ctx, org.ID, groupID, doer.ID)
}
