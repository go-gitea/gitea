// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"strings"
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/require"
)

func TestAddUniqueAccessTokenNameIndex(t *testing.T) {
	type AccessToken struct {
		ID   int64 `xorm:"pk autoincr"`
		UID  int64 `xorm:"INDEX"`
		Name string
	}

	x, cleanup := migrationtest.PrepareTestEnv(t, 0, new(AccessToken))
	defer cleanup()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert(
		&AccessToken{UID: 1, Name: "Token"},
		&AccessToken{UID: 1, Name: "Token"},
		&AccessToken{UID: 1, Name: "Token-2"},
		&AccessToken{UID: 2, Name: "Token"},
		&AccessToken{UID: 1, Name: strings.Repeat("A", 255)},
		&AccessToken{UID: 1, Name: strings.Repeat("A", 255)},
	)
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, AddUniqueAccessTokenNameIndex(t.Context(), x))
		var tokens []AccessToken
		require.NoError(t, x.Asc("id").Find(&tokens))
		require.Equal(t, []AccessToken{
			{ID: 1, UID: 1, Name: "Token"},
			{ID: 2, UID: 1, Name: "Token-3"},
			{ID: 3, UID: 1, Name: "Token-2"},
			{ID: 4, UID: 2, Name: "Token"},
			{ID: 5, UID: 1, Name: strings.Repeat("A", 255)},
			{ID: 6, UID: 1, Name: strings.Repeat("A", 253) + "-6"},
		}, tokens)
	}
	_, err = x.Insert(&AccessToken{UID: 1, Name: "Token"})
	require.Error(t, err)
	_, err = x.Insert(&AccessToken{UID: 3, Name: "Token"})
	require.NoError(t, err)
}
