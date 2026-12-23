// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package ldap

import (
	"testing"

	"gitea.dev/models/unittest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveLDAPUsername(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	t.Run("valid username is preserved", func(t *testing.T) {
		got, err := resolveLDAPUsername(t.Context(), "john.doe")
		require.NoError(t, err)
		assert.Equal(t, "john.doe", got)
	})

	t.Run("invalid username is normalized when available", func(t *testing.T) {
		got, err := resolveLDAPUsername(t.Context(), "foo.-baz")
		require.NoError(t, err)
		assert.Equal(t, "foo-baz", got)

		got, err = resolveLDAPUsername(t.Context(), ".jane__doe.")
		require.NoError(t, err)
		assert.Equal(t, "jane-doe", got)
	})

	t.Run("normalized username is not used if already taken", func(t *testing.T) {
		// "user2" already exists in test fixtures
		got, err := resolveLDAPUsername(t.Context(), ".user2.")
		require.NoError(t, err)
		assert.Equal(t, ".user2.", got)
	})

	t.Run("unnormalizable username returns raw value", func(t *testing.T) {
		got, err := resolveLDAPUsername(t.Context(), "-.-")
		require.NoError(t, err)
		assert.Equal(t, "-.-", got)

		got, err = resolveLDAPUsername(t.Context(), "new😀user")
		require.NoError(t, err)
		assert.Equal(t, "new😀user", got)
	})
}
