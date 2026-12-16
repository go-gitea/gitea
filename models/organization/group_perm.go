// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package organization

import (
	"context"

	"gitea.dev/models/perm"
)

// CanCreateRepoInGroup returns whether the user may create repositories in the group, or at the top level for group 0
func CanCreateRepoInGroup(ctx context.Context, orgID, groupID, uid int64) (bool, error) {
	if groupID == 0 {
		return CanCreateOrgRepo(ctx, orgID, uid)
	}
	teams, err := GetUserOrgTeams(ctx, orgID, uid)
	if err != nil || hasOwnerTeam(teams) {
		return err == nil, err
	}
	var creators []*Team
	for _, t := range teams {
		if t.CanCreateOrgRepo || t.AccessMode >= perm.AccessModeAdmin {
			creators = append(creators, t)
		}
	}
	covering, err := teamsCovering(ctx, orgID, creators, groupID)
	return len(covering) > 0, err
}

// CanCreateOrgRepoAnywhere returns whether the user may create repositories somewhere in the organization, at the top level or in a group
func CanCreateOrgRepoAnywhere(ctx context.Context, orgID, uid int64) (bool, error) {
	teams, err := GetUserOrgTeams(ctx, orgID, uid)
	if err != nil {
		return false, err
	}
	coversGroups := false
	for _, t := range teams {
		if t.AccessMode >= perm.AccessModeOwner || t.CanCreateOrgRepo {
			return true, nil
		}
		// an admin team may create repositories in the groups it covers, as CanCreateRepoInGroup allows
		coversGroups = coversGroups || t.AccessMode >= perm.AccessModeAdmin && (t.IsGroupScoped || t.IncludesAllRepositories)
	}
	if !coversGroups {
		return false, nil
	}
	return OwnerHasGroups(ctx, orgID)
}

// CanManageGroup returns whether the user may change the group's settings, subgroups and contents, or the top level for group 0
func CanManageGroup(ctx context.Context, orgID, groupID, uid int64) (bool, error) {
	teams, err := GetUserOrgTeams(ctx, orgID, uid)
	if err != nil || hasOwnerTeam(teams) || groupID == 0 {
		return err == nil && hasOwnerTeam(teams), err
	}
	var admins []*Team
	for _, t := range teams {
		if t.AccessMode >= perm.AccessModeAdmin {
			admins = append(admins, t)
		}
	}
	covering, err := teamsCovering(ctx, orgID, admins, groupID)
	return len(covering) > 0, err
}

// GroupCoverage answers CanCreateRepoInGroup and CanManageGroup for many groups of one organization with one load
type GroupCoverage struct {
	owner          bool
	create, manage groupSet
}

type groupSet struct {
	all    bool
	groups GroupScope
}

func (s *groupSet) add(t *Team, scope GroupScope) {
	s.all = s.all || t.IncludesAllRepositories
	for id := range scope {
		s.groups[id] = true
	}
}

// LoadGroupCoverage loads the user's teams in the organization and the groups they cover
func LoadGroupCoverage(ctx context.Context, orgID, uid int64, tree *GroupTree) (*GroupCoverage, error) {
	teams, err := GetUserOrgTeams(ctx, orgID, uid)
	if err != nil {
		return nil, err
	}
	c := &GroupCoverage{owner: hasOwnerTeam(teams), create: groupSet{groups: GroupScope{}}, manage: groupSet{groups: GroupScope{}}}
	if c.owner {
		return c, nil
	}
	for _, t := range teams {
		if !t.CanCreateOrgRepo && t.AccessMode < perm.AccessModeAdmin {
			continue
		}
		var scope GroupScope
		if t.IsGroupScoped {
			if scope, err = LoadGroupScope(ctx, t, tree); err != nil {
				return nil, err
			}
		}
		c.create.add(t, scope)
		if t.AccessMode >= perm.AccessModeAdmin {
			c.manage.add(t, scope)
		}
	}
	return c, nil
}

// CanCreateRepoIn returns whether the user may create repositories in the group, which must not be the top level
func (c *GroupCoverage) CanCreateRepoIn(groupID int64) bool {
	return c.owner || c.create.all || c.create.groups[groupID]
}

// CanManage returns whether the user may manage the group, which must not be the top level
func (c *GroupCoverage) CanManage(groupID int64) bool {
	return c.owner || c.manage.all || c.manage.groups[groupID]
}
