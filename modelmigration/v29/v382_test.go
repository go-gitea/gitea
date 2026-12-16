// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSplitTagProtectionDeletePermission(t *testing.T) {
	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(protectedTagV382))
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert([]*protectedTagV382{
		{Config: `{"allowlist_user_ids":[2],"allowlist_team_ids":[1]}`},
		{Config: `{}`},
		{Config: `{"allowlist_user_ids":[3],"delete_allowlist_user_ids":[4]}`},
	})
	require.NoError(t, err)
	require.NoError(t, SplitTagProtectionDeletePermission(t.Context(), x))
	require.NoError(t, SplitTagProtectionDeletePermission(t.Context(), x)) // a retry must keep the migrated config

	var tags []protectedTagV382
	require.NoError(t, x.Asc("id").Find(&tags))
	require.Len(t, tags, 3)
	assert.JSONEq(t, `{"allowlist_user_ids":[2],"allowlist_team_ids":[1],"delete_allowlist_user_ids":[2],"delete_allowlist_team_ids":[1]}`, tags[0].Config)
	assert.JSONEq(t, `{}`, tags[1].Config)
	assert.JSONEq(t, `{"allowlist_user_ids":[3],"delete_allowlist_user_ids":[4]}`, tags[2].Config)
}
