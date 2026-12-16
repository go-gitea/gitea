// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package organization

import (
	"context"
	"strings"

	"gitea.dev/models/db"
)

// GroupRedirect maps an old group path segment to the group that was renamed or moved away from it
type GroupRedirect struct {
	ID        int64  `xorm:"pk autoincr"`
	OwnerID   int64  `xorm:"UNIQUE(s) NOT NULL"`
	ParentID  int64  `xorm:"UNIQUE(s) NOT NULL DEFAULT 0"`
	LowerName string `xorm:"UNIQUE(s) NOT NULL"`
	GroupID   int64  `xorm:"INDEX NOT NULL"`
}

func (GroupRedirect) TableName() string {
	return "org_group_redirect"
}

// LookupGroupRedirect returns the ID of the group that used to be at the given place, or 0
func LookupGroupRedirect(ctx context.Context, ownerID, parentID int64, name string) (int64, error) {
	r := &GroupRedirect{}
	has, err := db.GetEngine(ctx).Where("owner_id = ? AND parent_id = ? AND lower_name = ?", ownerID, parentID, strings.ToLower(name)).Get(r)
	if err != nil || !has {
		return 0, err
	}
	return r.GroupID, nil
}

// NewGroupRedirect records that the group used to be at the given place, replacing any older redirect there
func NewGroupRedirect(ctx context.Context, ownerID, parentID int64, oldName string, groupID int64) error {
	lowerName := strings.ToLower(oldName)
	if err := DeleteGroupRedirectAt(ctx, ownerID, parentID, lowerName); err != nil {
		return err
	}
	return db.Insert(ctx, &GroupRedirect{OwnerID: ownerID, ParentID: parentID, LowerName: lowerName, GroupID: groupID})
}

// DeleteGroupRedirectAt removes the redirect at the given place, which a new group or repository now uses
func DeleteGroupRedirectAt(ctx context.Context, ownerID, parentID int64, name string) error {
	_, err := db.GetEngine(ctx).Where("owner_id = ? AND parent_id = ? AND lower_name = ?", ownerID, parentID, strings.ToLower(name)).Delete(new(GroupRedirect))
	return err
}

// DeleteGroupRedirectsTo removes all redirects to the group
func DeleteGroupRedirectsTo(ctx context.Context, groupID int64) error {
	_, err := db.GetEngine(ctx).Where("group_id = ?", groupID).Delete(new(GroupRedirect))
	return err
}
