// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package namespace

import (
	"context"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/util"

	"xorm.io/builder"
)

// ErrPrivateGroup is returned when a change would make something more visible than the private group it is in
var ErrPrivateGroup = util.NewInvalidArgumentErrorf("a private group can only contain private groups and repositories without public access")

// ClaimRepoName checks that a repository named name can be in groupID and drops the group redirects it now shadows
func ClaimRepoName(ctx context.Context, ownerID, groupID int64, name string) error {
	if err := CheckRepoName(ctx, ownerID, groupID, name); err != nil {
		return err
	}
	_, err := db.GetEngine(ctx).
		Where(builder.Eq{"owner_id": ownerID, "lower_name": strings.ToLower(name)}.And(builder.In("parent_id", 0, groupID))).
		Delete(new(organization.GroupRedirect))
	return err
}

// ClaimGroupName checks that a group named name can be under parentID and drops the redirects it now shadows
func ClaimGroupName(ctx context.Context, ownerID, parentID int64, name string, excludeGroupID int64) error {
	if err := CheckGroupName(ctx, ownerID, parentID, name, excludeGroupID); err != nil {
		return err
	}
	if err := organization.DeleteGroupRedirectAt(ctx, ownerID, parentID, name); err != nil {
		return err
	}
	if parentID == 0 {
		return repo_model.DeleteRedirect(ctx, ownerID, name)
	}
	return nil
}

// InPrivateGroup returns whether the group or one of its ancestors is private
func InPrivateGroup(tree *organization.GroupTree, groupID int64) bool {
	for _, g := range tree.Ancestors(groupID) {
		if g.IsPrivate() {
			return true
		}
	}
	return false
}

// CheckSubtreePrivate returns ErrPrivateGroup unless every group below the groups and every repository in them is private,
// and none of those repositories grants anonymous or everyone access
func CheckSubtreePrivate(ctx context.Context, tree *organization.GroupTree, groupIDs ...int64) error {
	all := make([]int64, 0, len(groupIDs))
	for _, id := range groupIDs {
		all = append(all, id)
		for _, d := range tree.Descendants(id) {
			if !tree.Get(d).IsPrivate() {
				return ErrPrivateGroup
			}
			all = append(all, d)
		}
	}
	return CheckReposPrivate(ctx, builder.In("group_id", all))
}

// CheckReposPrivate returns ErrPrivateGroup if a repository matching the condition is public or grants public unit access
func CheckReposPrivate(ctx context.Context, repoCond builder.Cond) error {
	if has, err := db.GetEngine(ctx).Where(repoCond).And("is_private = ?", false).Exist(new(repo_model.Repository)); err != nil {
		return err
	} else if has {
		return ErrPrivateGroup
	}
	has, err := db.GetEngine(ctx).
		Where(builder.In("repo_id", builder.Select("id").From("repository").Where(repoCond))).
		And(builder.Gt{"anonymous_access_mode": 0}.Or(builder.Gt{"everyone_access_mode": 0})).
		Exist(new(repo_model.RepoUnit))
	if err != nil {
		return err
	} else if has {
		return ErrPrivateGroup
	}
	return nil
}
