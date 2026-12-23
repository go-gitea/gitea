// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAddTokenHashToActionRunnerToken(t *testing.T) {
	type ActionRunnerToken struct {
		ID    int64  `xorm:"pk autoincr"`
		Token string `xorm:"UNIQUE"`
	}

	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(ActionRunnerToken))
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert(&ActionRunnerToken{Token: "abc"}, &ActionRunnerToken{Token: "def"})
	require.NoError(t, err)
	require.NoError(t, AddTokenHashToActionRunnerToken(t.Context(), x))

	var hashes []string
	require.NoError(t, x.Table("action_runner_token").Asc("id").Cols("token_hash").Find(&hashes))
	assert.Equal(t, []string{
		"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
		"cb8379ac2098aa165029e3938a51da0bcecfc008fd6795f401178647f96c5b34",
	}, hashes)
}
