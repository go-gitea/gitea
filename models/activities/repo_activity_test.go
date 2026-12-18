// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package activities_test

import (
	"testing"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRankActivityAuthors(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	require.NoError(t, user_model.UpdateUserCols(t.Context(), &user_model.User{ID: 2, Type: user_model.UserTypeBot}, "type"))

	top, err := activities_model.RankActivityAuthors(t.Context(), []*git.CodeActivityAuthor{
		{Name: "No email", Commits: 99},
		{Name: "Guest", Email: "guest@example.org", Commits: 9},
		{Email: "user10@example.com", Commits: 7},
		{Name: "Org author", Email: "org3@example.com", Commits: 6},
		{Email: "user2@example.com", Commits: 5},
		{Email: "user101@example.com", Commits: 3},
	}, 4)
	require.NoError(t, err)
	require.Len(t, top, 4)
	assert.Equal(t, "user10", top[0].Login)
	assert.EqualValues(t, 10, top[0].Commits)
	assert.Equal(t, "Guest", top[1].Name)
	assert.Empty(t, top[1].Login)
	assert.Equal(t, "Org author", top[2].Name)
	assert.Empty(t, top[2].Login)
	assert.Equal(t, "user2", top[3].Login)
}
