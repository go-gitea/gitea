// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"context"

	"gitea.dev/models/db"
)

// SetGroupPathOfGroup updates the cached group path of the repositories directly in the group
func SetGroupPathOfGroup(ctx context.Context, ownerID, groupID int64, groupPath string) error {
	_, err := db.GetEngine(ctx).Where("owner_id = ? AND group_id = ?", ownerID, groupID).
		Cols("group_path").NoAutoTime().Update(&Repository{GroupPath: groupPath})
	return err
}

// SetRepositoryGroup places the repository in the group, or at the owner's top level for group 0
func SetRepositoryGroup(ctx context.Context, repo *Repository, groupID int64, groupPath string) error {
	repo.GroupID, repo.GroupPath = groupID, groupPath
	_, err := db.GetEngine(ctx).ID(repo.ID).Cols("group_id", "group_path").NoAutoTime().Update(repo)
	return err
}
