// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHasTagPathCollision(t *testing.T) {
	dir := t.TempDir()
	collides := func(written ...RefName) bool {
		ok, err := HasTagPathCollision(dir, written, []string{"v1", "rel/v2"})
		require.NoError(t, err)
		return ok
	}
	assert.False(t, collides("refs/tags/v1", "refs/tags/v3", "refs/heads/v1", "refs/tags/rel", "refs/tags/"))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a"), nil, 0o600))
	_, err := os.Stat(filepath.Join(dir, "A"))
	foldsCase := err == nil
	assert.Equal(t, foldsCase, collides("refs/tags/v1", "refs/TAGS/v1"))
	assert.Equal(t, foldsCase, collides("refs/tags/REL"))
	assert.Equal(t, foldsCase, collides("refs/tags/REL", "refs/tags/a", "refs/tags/b"))
}

func TestRefName(t *testing.T) {
	// Test branch names (with and without slash).
	assert.Equal(t, "foo", RefName("refs/heads/foo").BranchName())
	assert.Equal(t, "feature/foo", RefName("refs/heads/feature/foo").BranchName())

	// Test tag names (with and without slash).
	assert.Equal(t, "foo", RefName("refs/tags/foo").TagName())
	assert.Equal(t, "release/foo", RefName("refs/tags/release/foo").TagName())

	// Test pull names
	pullIndex, ok := RefName("refs/pull/1/head").PullIndex()
	assert.True(t, ok)
	assert.EqualValues(t, 1, pullIndex)
	assert.True(t, RefName("refs/pull/1/head").IsPull())
	assert.True(t, RefName("refs/pull/1/merge").IsPull())
	assert.Equal(t, "my/pull", RefName("refs/pull/my/pull/head").ShortName())

	// Test for branch names
	assert.Equal(t, "main", RefName("refs/for/main").ForBranchName())
	assert.Equal(t, "my/branch", RefName("refs/for/my/branch").ForBranchName())

	// Test commit hashes.
	assert.Equal(t, "c0ffee", RefName("c0ffee").ShortName())
}

func TestRefWebLinkPath(t *testing.T) {
	assert.Equal(t, "branch/foo", RefName("refs/heads/foo").RefWebLinkPath())
	assert.Equal(t, "tag/foo", RefName("refs/tags/foo").RefWebLinkPath())
	assert.Equal(t, "commit/c0ffee", RefName("c0ffee").RefWebLinkPath())
}

func TestParseRefSuffix(t *testing.T) {
	cases := []struct {
		ref, name, suffix string
	}{
		{"main", "main", ""},
		{"main^", "main", "^"},
		{"main^2", "main", "^2"},
		{"main~3", "main", "~3"},
		{"main@{yesterday}", "main", "@{yesterday}"},
		{"main~2^", "main", "~2^"},
		{"main^~2", "main", "^~2"},
	}
	for _, c := range cases {
		name, suffix := ParseRefSuffix(c.ref)
		assert.Equal(t, c.name, name, "ref: %s", c.ref)
		assert.Equal(t, c.suffix, suffix, "ref: %s", c.ref)
	}
}
