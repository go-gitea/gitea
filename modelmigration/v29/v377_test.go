// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"strings"
	"testing"

	"gitea.dev/modelmigration/migrationtest"
	"gitea.dev/modules/setting"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWidenExternalLoginUserTokens(t *testing.T) {
	if !setting.Database.Type.IsMSSQL() {
		t.Skip("Only MSSQL needs a migration to widen the external login token columns")
	}

	type ExternalLoginUser struct {
		ExternalID        string `xorm:"pk NOT NULL"`
		LoginSourceID     int64  `xorm:"pk NOT NULL"`
		AccessToken       string
		AccessTokenSecret string
		RefreshToken      string
	}

	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(ExternalLoginUser))
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}

	require.NoError(t, WidenExternalLoginUserTokens(t.Context(), x))

	long := strings.Repeat("界", 1000)
	login := &ExternalLoginUser{
		ExternalID:        "external-id",
		LoginSourceID:     1,
		AccessToken:       long,
		AccessTokenSecret: long,
		RefreshToken:      long,
	}
	_, err := x.Insert(login)
	require.NoError(t, err)

	got := &ExternalLoginUser{ExternalID: login.ExternalID, LoginSourceID: login.LoginSourceID}
	has, err := x.Get(got)
	require.NoError(t, err)
	require.True(t, has)
	assert.Equal(t, long, got.AccessToken)
	assert.Equal(t, long, got.AccessTokenSecret)
	assert.Equal(t, long, got.RefreshToken)
}
