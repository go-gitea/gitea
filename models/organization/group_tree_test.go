// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package organization

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGroupTree(t *testing.T) {
	tree := NewGroupTree([]*Group{
		{ID: 1, Name: "a"},
		{ID: 2, ParentID: 1, Name: "b"},
		{ID: 3, ParentID: 2, Name: "c"},
		{ID: 4, ParentID: 1, Name: "d"},
		{ID: 5, Name: "e"},
		{ID: 6, ParentID: 7, Name: "cycle1"},
		{ID: 7, ParentID: 6, Name: "cycle2"},
	})

	assert.Equal(t, "a/b/c", tree.Path(3))
	assert.Equal(t, "a", tree.Path(1))
	assert.Empty(t, tree.Path(0))
	assert.Empty(t, tree.Path(99))
	assert.Equal(t, 3, tree.Depth(3))
	assert.Equal(t, 0, tree.Depth(0))
	assert.Equal(t, 3, tree.Height(1))
	assert.Equal(t, 1, tree.Height(5))
	assert.Equal(t, 2, tree.Height(6))
	assert.ElementsMatch(t, []int64{2, 3, 4}, tree.Descendants(1))
	assert.Empty(t, tree.Descendants(3))
	assert.ElementsMatch(t, []int64{1, 5}, []int64{tree.Children(0)[0].ID, tree.Children(0)[1].ID})

	assert.True(t, tree.IsAncestorOrSelf(1, 3))
	assert.True(t, tree.IsAncestorOrSelf(3, 3))
	assert.False(t, tree.IsAncestorOrSelf(4, 3))

	assert.True(t, tree.WouldCycle(1, 3))
	assert.True(t, tree.WouldCycle(2, 2))
	assert.False(t, tree.WouldCycle(3, 4))
	assert.False(t, tree.WouldCycle(3, 0))

	assert.Nil(t, tree.Ancestors(6), "a cyclic chain must not loop")
	assert.ElementsMatch(t, []int64{7}, tree.Descendants(6))
}
