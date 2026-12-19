// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package context_test

import (
	"testing"

	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	module_auth "gitea.dev/modules/auth"
	codespace_service "gitea.dev/services/codespace"
	"gitea.dev/services/contexttest"

	"github.com/stretchr/testify/assert"
)

func TestCodespaceTokenAllowsRepository(t *testing.T) {
	ctx, _ := contexttest.MockContext(t, "GET /user2/repo1.git/info/refs")
	ctx.Data[module_auth.CodespaceTokenAuthDataKey] = &codespace_service.GiteaTokenAuthSnapshot{
		RepoID:                1,
		RepositoryPermissions: map[int64]map[unit.Type]perm.AccessMode{2: {unit.TypeCode: perm.AccessModeRead}},
	}
	private := &repo_model.Repository{ID: 2, IsPrivate: true}
	public := &repo_model.Repository{ID: 3, Owner: &user_model.User{}}
	assert.True(t, ctx.CodespaceTokenAllowsRepository(private, unit.TypeCode, perm.AccessModeRead))
	assert.False(t, ctx.CodespaceTokenAllowsRepository(private, unit.TypeCode, perm.AccessModeWrite))
	assert.False(t, ctx.CodespaceTokenAllowsRepository(private, unit.TypeWiki, perm.AccessModeRead))
	assert.True(t, ctx.CodespaceTokenAllowsRepository(public, unit.TypeCode, perm.AccessModeRead))
	assert.False(t, ctx.CodespaceTokenAllowsRepository(public, unit.TypeCode, perm.AccessModeWrite))
	assert.False(t, ctx.CodespaceTokenAllowsRepository(nil, unit.TypeCode, perm.AccessModeWrite))
}
