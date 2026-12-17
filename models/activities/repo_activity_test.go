// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package activities_test

import (
	"testing"

	activities_model "gitea.dev/models/activities"
	"gitea.dev/models/db"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRankActivityAuthors(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Service.NoReplyAddress, "noreply.test")()
	_, err := db.GetEngine(t.Context()).ID(2).Cols("type").Update(&user_model.User{Type: user_model.UserTypeBot})
	require.NoError(t, err)

	authors := []*git.CodeActivityAuthor{
		{Name: "No email", Commits: 99},
		{Name: "Guest", Email: "guest@example.org", Commits: 9},
		{Email: "user10@example.com", Commits: 7},
		{Name: "Org author", Email: "org3@example.com", Commits: 6},
		{Email: "2+oldname@noreply.test", Commits: 5},
		{Email: "user101@example.com", Commits: 3},
	}

	top, err := activities_model.RankActivityAuthors(t.Context(), authors, 4)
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
