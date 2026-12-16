// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package organization

import (
	"context"
	"strings"
)

// GroupTree is an in-memory view of all groups of one owner
type GroupTree struct {
	byID     map[int64]*Group
	children map[int64][]*Group // parent ID → children, 0 for the top level
}

func NewGroupTree(groups []*Group) *GroupTree {
	t := &GroupTree{byID: make(map[int64]*Group, len(groups)), children: map[int64][]*Group{}}
	for _, g := range groups {
		t.byID[g.ID] = g
		t.children[g.ParentID] = append(t.children[g.ParentID], g)
	}
	return t
}

func LoadGroupTree(ctx context.Context, ownerID int64) (*GroupTree, error) {
	groups, err := GetGroupsByOwnerID(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	return NewGroupTree(groups), nil
}

func (t *GroupTree) Get(id int64) *Group {
	return t.byID[id]
}

func (t *GroupTree) Groups() []*Group {
	groups := make([]*Group, 0, len(t.byID))
	for _, g := range t.byID {
		groups = append(groups, g)
	}
	return groups
}

func (t *GroupTree) Children(parentID int64) []*Group {
	return t.children[parentID]
}

// Ancestors returns the chain from the top-level group down to the group itself, or nil if the chain is broken or cyclic
func (t *GroupTree) Ancestors(id int64) []*Group {
	var chain []*Group
	for id != 0 {
		g := t.byID[id]
		if g == nil || len(chain) > len(t.byID) {
			return nil
		}
		chain = append(chain, g)
		id = g.ParentID
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

// Path returns the group names from the top level down, joined by "/"
func (t *GroupTree) Path(id int64) string {
	chain := t.Ancestors(id)
	names := make([]string, len(chain))
	for i, g := range chain {
		names[i] = g.Name
	}
	return strings.Join(names, "/")
}

// Depth returns the number of groups on the path to the group, 0 for the top level
func (t *GroupTree) Depth(id int64) int {
	return len(t.Ancestors(id))
}

// Height returns the number of levels of the subtree rooted at the group, including the group
func (t *GroupTree) Height(id int64) int {
	return t.height(id, map[int64]bool{})
}

func (t *GroupTree) height(id int64, seen map[int64]bool) int {
	seen[id] = true // a corrupted cyclic chain would otherwise overflow the stack and crash the process
	height := 0
	for _, c := range t.children[id] {
		if !seen[c.ID] {
			height = max(height, t.height(c.ID, seen))
		}
	}
	return height + 1
}

// Descendants returns the IDs of all groups below the group, without the group itself
func (t *GroupTree) Descendants(id int64) []int64 {
	var ids []int64
	queue := []int64{id}
	seen := map[int64]bool{id: true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, c := range t.children[cur] {
			if !seen[c.ID] {
				seen[c.ID] = true
				ids = append(ids, c.ID)
				queue = append(queue, c.ID)
			}
		}
	}
	return ids
}

// IsAncestorOrSelf returns whether ancestorID is the group itself or one of its ancestors
func (t *GroupTree) IsAncestorOrSelf(ancestorID, id int64) bool {
	for _, g := range t.Ancestors(id) {
		if g.ID == ancestorID {
			return true
		}
	}
	return false
}

// WouldCycle returns whether moving the group under newParentID would make it its own ancestor
func (t *GroupTree) WouldCycle(id, newParentID int64) bool {
	return newParentID != 0 && t.IsAncestorOrSelf(id, newParentID)
}
