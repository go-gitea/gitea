// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"testing"

	git_model "gitea.dev/models/git"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToCommitStatuses(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	statuses := []*git_model.CommitStatus{
		{RepoID: 1, SHA: "sha1", Index: 1, CreatorID: 2},
		{RepoID: 1, SHA: "sha1", Index: 2, CreatorID: 2},
		{RepoID: 1, SHA: "sha1", Index: 3, CreatorID: 0},
		{RepoID: 1, SHA: "sha1", Index: 4, CreatorID: user_model.ActionsUserID},
		{RepoID: 1, SHA: "sha1", Index: 5, CreatorID: 999999},
	}
	apiStatuses := ToCommitStatuses(t.Context(), statuses)
	require.Len(t, apiStatuses, 5)
	assert.Equal(t, "user2", apiStatuses[0].Creator.UserName)
	assert.Equal(t, "user2", apiStatuses[1].Creator.UserName)
	assert.Nil(t, apiStatuses[2].Creator)
	assert.Equal(t, user_model.NewActionsUser().Name, apiStatuses[3].Creator.UserName)
	assert.Equal(t, user_model.GhostUserName, apiStatuses[4].Creator.UserName)
}
