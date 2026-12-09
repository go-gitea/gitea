// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsRemoteNotExistError(t *testing.T) {
	_, err := GetRemoteAddress(t.Context(), mockRepository("repo1_bare"), "no-such-remote")
	assert.True(t, IsRemoteNotExistError(err))
}

func TestSanitizeRemoteAddr(t *testing.T) {
	assert.Equal(t, "https://example.com/a/b.git", SanitizeRemoteAddr("https://user:password@example.com/a/b.git"))
	assert.Equal(t, "git@example.com:a/b.git", SanitizeRemoteAddr("git@example.com:a/b.git"))
	assert.Equal(t, "/path/to/a b", SanitizeRemoteAddr("/path/to/a b"))
}
