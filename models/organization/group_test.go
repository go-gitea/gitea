// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package organization_test

import (
	"testing"

	"gitea.dev/models/organization"
	"gitea.dev/models/unittest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGroups(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	g, err := organization.GetGroupByName(t.Context(), 3, 1, "BACKEND")
	require.NoError(t, err)
	assert.EqualValues(t, 2, g.ID)
	_, err = organization.GetGroupByID(t.Context(), 2, g.ID)
	assert.True(t, organization.IsErrGroupNotExist(err), "a group of another owner must not be found")

	tree, err := organization.LoadGroupTree(t.Context(), 3)
	require.NoError(t, err)
	assert.Equal(t, "platform/Backend", tree.Path(2))
	assert.True(t, tree.Get(3).IsPrivate())

	has, err := organization.OwnerHasGroups(t.Context(), 3)
	require.NoError(t, err)
	assert.True(t, has)
	has, err = organization.OwnerHasGroups(t.Context(), 2)
	require.NoError(t, err)
	assert.False(t, has)

	require.NoError(t, organization.NewGroupRedirect(t.Context(), 3, 1, "Old", 2))
	id, err := organization.LookupGroupRedirect(t.Context(), 3, 1, "old")
	require.NoError(t, err)
	assert.EqualValues(t, 2, id)
	require.NoError(t, organization.NewGroupRedirect(t.Context(), 3, 1, "old", 3))
	id, err = organization.LookupGroupRedirect(t.Context(), 3, 1, "old")
	require.NoError(t, err)
	assert.EqualValues(t, 3, id, "a newer redirect replaces the older one")
	require.NoError(t, organization.DeleteGroupRedirectsTo(t.Context(), 3))
	id, err = organization.LookupGroupRedirect(t.Context(), 3, 1, "old")
	require.NoError(t, err)
	assert.Zero(t, id)
}
