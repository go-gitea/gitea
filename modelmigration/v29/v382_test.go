// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDeleteActivityPubKeyPairs(t *testing.T) {
	type UserSetting struct {
		SettingKey string
	}

	x, cleanup := migrationtest.PrepareTestEnv(t, 0, new(UserSetting))
	defer cleanup()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert([]UserSetting{
		{SettingKey: "activitypub.priv_pem"},
		{SettingKey: "activitypub.pub_pem"},
		{SettingKey: "issue.hidden_comment_types"},
	})
	require.NoError(t, err)

	require.NoError(t, DeleteActivityPubKeyPairs(t.Context(), x))

	var rows []UserSetting
	require.NoError(t, x.Find(&rows))
	assert.Equal(t, []UserSetting{{SettingKey: "issue.hidden_comment_types"}}, rows)
}
