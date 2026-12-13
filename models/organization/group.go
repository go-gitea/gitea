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

// OwnerNameHasGroups returns whether the user or organization with the lower-case name has at least one group
func OwnerNameHasGroups(ctx context.Context, lowerOwnerName string) (bool, error) {
	return db.GetEngine(ctx).Table("org_group").
		Join("INNER", "`user`", "`user`.id = org_group.owner_id").
		Where("`user`.lower_name = ?", lowerOwnerName).
		Exist()
}

// GroupPathCandidate is a group, or a redirect to a group, that a path segment may name
type GroupPathCandidate struct {
	ID         int64 // the group, or 0 for a redirect
	ParentID   int64
	LowerName  string
	RedirectTo int64               // the group a redirect points to
	Visibility structs.VisibleType // of the group, or of the group a redirect points to
}

// FindGroupPathCandidates returns the groups and group redirects of the owner whose names are among lowerNames, in one query
func FindGroupPathCandidates(ctx context.Context, lowerOwnerName string, lowerNames []string) ([]*GroupPathCandidate, error) {
	in := strings.Repeat("?,", len(lowerNames))
	in = in[:len(in)-1]
	sql := "SELECT g.id, g.parent_id, g.lower_name, 0 AS redirect_to, g.visibility FROM org_group g INNER JOIN `user` u ON u.id = g.owner_id" +
		" WHERE u.lower_name = ? AND g.lower_name IN (" + in + ")" +
		" UNION ALL SELECT 0 AS id, r.parent_id, r.lower_name, r.group_id AS redirect_to, t.visibility FROM org_group_redirect r INNER JOIN `user` u ON u.id = r.owner_id" +
		" INNER JOIN org_group t ON t.id = r.group_id WHERE u.lower_name = ? AND r.lower_name IN (" + in + ")"
	args := make([]any, 0, 2*len(lowerNames)+3)
	args = append(args, sql, lowerOwnerName)
	for _, name := range lowerNames {
		args = append(args, name)
	}
	args = append(args, lowerOwnerName)
	for _, name := range lowerNames {
		args = append(args, name)
	}
	var candidates []*GroupPathCandidate
	return candidates, db.GetEngine(ctx).SQL(args[0], args[1:]...).Find(&candidates)
}
