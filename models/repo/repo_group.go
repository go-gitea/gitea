// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"context"
	"net/url"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/modules/setting"
)

// GroupCrumb is one organization group on the path of a repository
type GroupCrumb struct {
	Name string
	Link string
}

// GroupCrumbs returns the repository's groups from the top level down, with their links
func (repo *Repository) GroupCrumbs() []GroupCrumb {
	if repo.GroupPath == "" {
		return nil
	}
	names := strings.Split(repo.GroupPath, "/")
	crumbs := make([]GroupCrumb, len(names))
	var link strings.Builder
	link.WriteString(setting.AppSubURL + "/" + url.PathEscape(repo.OwnerName))
	for i, name := range names {
		link.WriteString("/" + url.PathEscape(name))
		crumbs[i] = GroupCrumb{Name: name, Link: link.String()}
	}
	return crumbs
}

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

// GetRepositoryGroupIDByName returns the group of the owner's repository with the lower-case name, following repository renames
func GetRepositoryGroupIDByName(ctx context.Context, lowerOwnerName, lowerName string) (groupID int64, found bool, err error) {
	found, err = db.GetEngine(ctx).Table("repository").Join("INNER", "`user`", "`user`.id = repository.owner_id").
		Where("`user`.lower_name = ? AND repository.lower_name = ?", lowerOwnerName, lowerName).Cols("repository.group_id").Get(&groupID)
	if err != nil || found {
		return groupID, found, err
	}
	found, err = db.GetEngine(ctx).Table("repo_redirect").Join("INNER", "repository", "repository.id = repo_redirect.redirect_repo_id").
		Join("INNER", "`user`", "`user`.id = repo_redirect.owner_id").
		Where("`user`.lower_name = ? AND repo_redirect.lower_name = ?", lowerOwnerName, lowerName).Cols("repository.group_id").Get(&groupID)
	return groupID, found, err
}
