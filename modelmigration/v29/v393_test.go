// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package v29

import (
	"testing"

	"gitea.dev/modelmigration/migrationtest"
	modules_base "gitea.dev/modules/base"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHashSessionIDs(t *testing.T) {
	// the schema as it is before this migration
	type Session struct {
		Key            string `xorm:"pk CHAR(16)"`
		Data           []byte `xorm:"BLOB"`
		LastAccessTime int64  `xorm:"expiry"`
	}

	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(Session))
	defer deferrable()
	if x == nil || t.Failed() {
		return
	}

	_, err := x.Insert([]*Session{
		{Key: "abcdefghijklmnop", Data: []byte("one"), LastAccessTime: 1},
		{Key: "ponmlkjihgfedcba", Data: []byte("two"), LastAccessTime: 2},
	})
	require.NoError(t, err)

	require.NoError(t, HashSessionIDs(t.Context(), x))

	var sessions []sessionV392
	require.NoError(t, x.Find(&sessions))
	require.Len(t, sessions, 2)

	dataByKey := make(map[string][]byte, len(sessions))
	for _, s := range sessions {
		dataByKey[s.Key] = s.Data
	}
	assert.Equal(t, []byte("one"), dataByKey[modules_base.EncodeSha256("abcdefghijklmnop")])
	assert.Equal(t, []byte("two"), dataByKey[modules_base.EncodeSha256("ponmlkjihgfedcba")])
}
