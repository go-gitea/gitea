// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package organization

import (
	"context"
	"fmt"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
)

// GroupMaxDepth is the maximum nesting depth of groups, as in GitLab
const GroupMaxDepth = 20

// Group is a node in an organization's tree of repository groups
type Group struct {
	ID          int64               `xorm:"pk autoincr"`
	OwnerID     int64               `xorm:"UNIQUE(s) INDEX NOT NULL"`
	ParentID    int64               `xorm:"UNIQUE(s) NOT NULL DEFAULT 0"`
	LowerName   string              `xorm:"UNIQUE(s) NOT NULL"`
	Name        string              `xorm:"NOT NULL"`
	Description string              `xorm:"TEXT"`
	Visibility  structs.VisibleType `xorm:"NOT NULL DEFAULT 0"` // only public or private
	CreatedUnix timeutil.TimeStamp  `xorm:"INDEX created"`
	UpdatedUnix timeutil.TimeStamp  `xorm:"INDEX updated"`
}

func (Group) TableName() string {
	return "org_group"
}

func init() {
	db.RegisterModel(new(Group))
	db.RegisterModel(new(GroupRedirect))
}

func (g *Group) IsPrivate() bool {
	return g.Visibility == structs.VisibleTypePrivate
}

type ErrGroupNotExist struct {
	OwnerID int64
	ID      int64
	Name    string
}

func IsErrGroupNotExist(err error) bool {
	_, ok := err.(ErrGroupNotExist)
	return ok
}

func (err ErrGroupNotExist) Error() string {
	return fmt.Sprintf("group does not exist [owner_id: %d, id: %d, name: %s]", err.OwnerID, err.ID, err.Name)
}

func (err ErrGroupNotExist) Unwrap() error {
	return util.ErrNotExist
}

// GetGroupByID returns the group with the given ID that belongs to the owner
func GetGroupByID(ctx context.Context, ownerID, id int64) (*Group, error) {
	g := &Group{}
	has, err := db.GetEngine(ctx).Where("id = ? AND owner_id = ?", id, ownerID).Get(g)
	if err != nil {
		return nil, err
	} else if !has {
		return nil, ErrGroupNotExist{OwnerID: ownerID, ID: id}
	}
	return g, nil
}

// GetGroupByName returns the child group of parentID with the given name
func GetGroupByName(ctx context.Context, ownerID, parentID int64, name string) (*Group, error) {
	g := &Group{}
	has, err := db.GetEngine(ctx).Where("owner_id = ? AND parent_id = ? AND lower_name = ?", ownerID, parentID, strings.ToLower(name)).Get(g)
	if err != nil {
		return nil, err
	} else if !has {
		return nil, ErrGroupNotExist{OwnerID: ownerID, Name: name}
	}
	return g, nil
}

// GetGroupsByOwnerID returns all groups of the owner, ordered by ID
func GetGroupsByOwnerID(ctx context.Context, ownerID int64) ([]*Group, error) {
	groups := make([]*Group, 0, 8)
	return groups, db.GetEngine(ctx).Where("owner_id = ?", ownerID).OrderBy("id").Find(&groups)
}

// OwnerHasGroups returns whether the owner has at least one group
func OwnerHasGroups(ctx context.Context, ownerID int64) (bool, error) {
	return db.GetEngine(ctx).Where("owner_id = ?", ownerID).Exist(new(Group))
}
