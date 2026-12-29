// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package auth_test

import (
	"testing"

	"gitea.dev/models/auth"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/base"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionKeyHashing(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()

	key := "abcdefghijklmnop"
	require.NoError(t, auth.UpdateSession(ctx, key, []byte("data"), true))

	got, exist, err := auth.GetSession(ctx, key)
	require.NoError(t, err)
	require.True(t, exist)
	// the stored column holds the sha256 of the session ID, not the plaintext
	assert.Equal(t, base.EncodeSha256(key), got.Key)
	assert.Equal(t, []byte("data"), got.Data)

	// a wrong key must not match
	_, exist, err = auth.GetSession(ctx, "ponmlkjihgfedcba")
	require.NoError(t, err)
	assert.False(t, exist)

	require.NoError(t, auth.UpdateSessionLastAccessTime(ctx, key))
	require.NoError(t, auth.DestroySession(ctx, key))
	_, exist, err = auth.GetSession(ctx, key)
	require.NoError(t, err)
	assert.False(t, exist)
}
