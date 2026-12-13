// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package organization

import (
	"context"
	"slices"

	"gitea.dev/models/db"
	"gitea.dev/models/perm"

	"xorm.io/builder"
)

// TeamGroup assigns a group, with its subgroups, to the repository scope of a group-scoped team
type TeamGroup struct {
	ID      int64 `xorm:"pk autoincr"`
	OrgID   int64 `xorm:"INDEX NOT NULL"`
	TeamID  int64 `xorm:"UNIQUE(s) NOT NULL"`
	GroupID int64 `xorm:"UNIQUE(s) INDEX NOT NULL"`
}

// GetTeamGroupIDs returns the groups assigned to the team
func GetTeamGroupIDs(ctx context.Context, teamID int64) ([]int64, error) {
	var ids []int64
	return ids, db.GetEngine(ctx).Table("team_group").Where("team_id = ?", teamID).OrderBy("group_id").Cols("group_id").Find(&ids)
}

// SetTeamGroups replaces the groups assigned to the team
func SetTeamGroups(ctx context.Context, team *Team, groupIDs []int64) error {
	if _, err := db.GetEngine(ctx).Where("team_id = ?", team.ID).Delete(new(TeamGroup)); err != nil {
		return err
	}
	rows := make([]*TeamGroup, 0, len(groupIDs))
	for _, id := range groupIDs {
		rows = append(rows, &TeamGroup{OrgID: team.OrgID, TeamID: team.ID, GroupID: id})
	}
	for chunk := range slices.Chunk(rows, 100) { // one statement per chunk stays within MSSQL's parameter limit
		if err := db.Insert(ctx, chunk); err != nil {
			return err
		}
	}
	return nil
}

// DeleteTeamGroupsOfGroup removes the group from the scope of all teams
func DeleteTeamGroupsOfGroup(ctx context.Context, groupID int64) error {
	_, err := db.GetEngine(ctx).Where("group_id = ?", groupID).Delete(new(TeamGroup))
	return err
}

// GetGroupScopedTeams returns the organization's group-scoped teams
func GetGroupScopedTeams(ctx context.Context, orgID int64) ([]*Team, error) {
	var teams []*Team
	return teams, db.GetEngine(ctx).Where("org_id = ? AND is_group_scoped = ?", orgID, true).OrderBy("id").Find(&teams)
}

// GroupScope is the set of groups a group-scoped team covers: its assigned groups and all their subgroups
type GroupScope map[int64]bool

// LoadGroupScope returns the groups covered by the team's assigned groups in the tree
func LoadGroupScope(ctx context.Context, team *Team, tree *GroupTree) (GroupScope, error) {
	ids, err := GetTeamGroupIDs(ctx, team.ID)
	if err != nil {
		return nil, err
	}
	scope := GroupScope{}
	for _, id := range ids {
		if tree.Get(id) == nil {
			continue
		}
		scope[id] = true
		for _, d := range tree.Descendants(id) {
			scope[d] = true
		}
	}
	return scope, nil
}

// teamsCovering returns which of the teams cover the group: all-repositories teams, and group-scoped teams with the group or an ancestor in their scope
func teamsCovering(ctx context.Context, orgID int64, teams []*Team, groupID int64) ([]*Team, error) {
	var tree *GroupTree
	var covering []*Team
	for _, t := range teams {
		switch {
		case t.IncludesAllRepositories:
			covering = append(covering, t)
		case t.IsGroupScoped && groupID != 0:
			if tree == nil {
				var err error
				if tree, err = LoadGroupTree(ctx, orgID); err != nil {
					return nil, err
				}
			}
			has, err := db.GetEngine(ctx).Where(builder.Eq{"team_id": t.ID}.And(builder.In("group_id", groupAndAncestorIDs(tree, groupID)))).Exist(new(TeamGroup))
			if err != nil {
				return nil, err
			} else if has {
				covering = append(covering, t)
			}
		}
	}
	return covering, nil
}

func groupAndAncestorIDs(tree *GroupTree, groupID int64) []int64 {
	chain := tree.Ancestors(groupID)
	ids := make([]int64, len(chain))
	for i, g := range chain {
		ids[i] = g.ID
	}
	return ids
}

// hasOwnerTeam returns whether one of the teams is the owners team
func hasOwnerTeam(teams []*Team) bool {
	for _, t := range teams {
		if t.AccessMode >= perm.AccessModeOwner {
			return true
		}
	}
	return false
}
