// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package context

import (
	"testing"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	deploykey_model "gitea.dev/models/deploykey"
	"gitea.dev/models/perm"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLookupRedirectUser(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	require.NoError(t, db.Insert(t.Context(), &user_model.Redirect{LowerName: "old-private", RedirectUserID: 23}, &user_model.Redirect{LowerName: "old-limited", RedirectUserID: 22}, &user_model.Redirect{LowerName: "old-deleted", RedirectUserID: 999}))
	restrictedMember := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
	restrictedMember.IsRestricted = true
	lookup := func(doer *user_model.User, oldName string) error {
		_, err := LookupRedirectUser(t.Context(), doer, oldName)
		return err
	}

	hidden := user_model.ErrUserRedirectNotExist{Name: "old-private"}
	assert.Equal(t, hidden, lookup(nil, "Old-Private"))
	assert.Equal(t, hidden, lookup(unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 4}), "old-private"))
	assert.NoError(t, lookup(restrictedMember, "old-private"))
	assert.Equal(t, user_model.ErrUserRedirectNotExist{Name: "old-limited"}, lookup(user_model.NewGhostUser(), "old-limited"))
	assert.Equal(t, user_model.ErrUserRedirectNotExist{Name: "old-deleted"}, lookup(nil, "old-deleted"))

	task := &actions_model.ActionTask{RepoID: 40}
	require.NoError(t, db.Insert(t.Context(), task))
	assert.NoError(t, lookup(user_model.NewActionsUserWithTaskID(task.ID), "old-private"))
	assert.Equal(t, hidden, lookup(user_model.NewActionsUserWithTaskID(47), "old-private"))
	key, err := deploykey_model.AddDeployKeyToken(t.Context(), 40, "ci", perm.AccessModeRead)
	require.NoError(t, err)
	assert.NoError(t, lookup(user_model.NewDeployKeyUserWithKeyID(key.ID), "old-private"))
}
