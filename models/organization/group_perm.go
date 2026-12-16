// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package organization

import (
	"context"

	"gitea.dev/models/perm"
)

// coversGroup returns whether the team's repository scope includes the group
func (t *Team) coversGroup(_ int64) bool {
	return t.IncludesAllRepositories
}

// CanCreateRepoInGroup returns whether the user may create repositories in the group, or at the top level for group 0
func CanCreateRepoInGroup(ctx context.Context, orgID, groupID, uid int64) (bool, error) {
	if groupID == 0 {
		return CanCreateOrgRepo(ctx, orgID, uid)
	}
	teams, err := GetUserOrgTeams(ctx, orgID, uid)
	if err != nil {
		return false, err
	}
	for _, t := range teams {
		if t.AccessMode >= perm.AccessModeOwner || (t.CanCreateOrgRepo || t.AccessMode >= perm.AccessModeAdmin) && t.coversGroup(groupID) {
			return true, nil
		}
	}
	return false, nil
}

// CanManageGroup returns whether the user may change the group's settings, subgroups and contents, or the top level for group 0
func CanManageGroup(ctx context.Context, orgID, groupID, uid int64) (bool, error) {
	teams, err := GetUserOrgTeams(ctx, orgID, uid)
	if err != nil {
		return false, err
	}
	for _, t := range teams {
		if t.AccessMode >= perm.AccessModeOwner || groupID != 0 && t.AccessMode >= perm.AccessModeAdmin && t.coversGroup(groupID) {
			return true, nil
		}
	}
	return false, nil
}
