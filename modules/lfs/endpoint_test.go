// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfs

import (
	"net/url"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func str2url(raw string) *url.URL {
	u, _ := url.Parse(raw)
	return u
}

func TestDetermineEndpoint(t *testing.T) {
	// Test cases
	cases := []struct {
		cloneurl string
		lfsurl   string
		expected *url.URL
	}{
		// case 0
		{
			cloneurl: "",
			lfsurl:   "",
			expected: nil,
		},
		// case 1
		{
			cloneurl: "https://git.com/repo",
			lfsurl:   "",
			expected: str2url("https://git.com/repo.git/info/lfs"),
		},
		// case 2
		{
			cloneurl: "https://git.com/repo.git",
			lfsurl:   "",
			expected: str2url("https://git.com/repo.git/info/lfs"),
		},
		// case 3
		{
			cloneurl: "",
			lfsurl:   "https://gitlfs.com/repo",
			expected: str2url("https://gitlfs.com/repo"),
		},
		// case 4
		{
			cloneurl: "https://git.com/repo.git",
			lfsurl:   "https://gitlfs.com/repo",
			expected: str2url("https://gitlfs.com/repo"),
		},
		// case 5
		{
			cloneurl: "git://git.com/repo.git",
			lfsurl:   "",
			expected: str2url("https://git.com/repo.git/info/lfs"),
		},
		// case 6
		{
			cloneurl: "",
			lfsurl:   "git://gitlfs.com/repo",
			expected: str2url("https://gitlfs.com/repo"),
		},
		// case 7
		{
			cloneurl: "ssh://git@git.com/owner/repo.git",
			lfsurl:   "",
			expected: str2url("https://git.com/owner/repo.git/info/lfs"),
		},
		// case 8
		{
			cloneurl: "git@git.com:owner/repo.git",
			lfsurl:   "",
			expected: str2url("https://git.com/owner/repo.git/info/lfs"),
		},
		// case 9
		{
			cloneurl: "",
			lfsurl:   "ssh://git@gitlfs.com/owner/repo.git/info/lfs",
			expected: str2url("https://gitlfs.com/owner/repo.git/info/lfs"),
		},
		{
			cloneurl: "https:/git.com/repo",
			lfsurl:   "",
			expected: nil,
		},
	}

	for n, c := range cases {
		ep := DetermineEndpoint(c.cloneurl, c.lfsurl)

		assert.Equal(t, c.expected, ep, "case %d: error should match", n)
	}
}

func TestLocalEndpointFilesystemClient(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "user@example.com")
	endpoint := DetermineEndpoint(filepath.ToSlash(dir), "")
	require.NotNil(t, endpoint)
	assert.Equal(t, filepath.Join(dir, "lfs", "objects"), newFilesystemClient(endpoint).lfsDir)
}
