// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"gitea.dev/modules/lfs"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDetermineLocalEndpoint(t *testing.T) {
	root := t.TempDir()
	repo := t.TempDir()
	gitDir := filepath.Join(repo, ".git")
	require.NoError(t, os.Mkdir(gitDir, 0o700))
	lfsRoot := t.TempDir()
	missing := filepath.Join(root, "does not exist")

	rootURL := util.FilePathToURL(root)
	gitURL := util.FilePathToURL(gitDir)
	lfsURL := util.FilePathToURL(lfsRoot)
	missingURL := util.FilePathToURL(missing)

	for _, tc := range []struct {
		cloneURL string
		lfsURL   string
		expected *url.URL
	}{
		{root, "", rootURL},
		{root, lfsRoot, lfsURL},
		{"https://git.com/repo.git", lfsRoot, lfsURL},
		{repo, "", gitURL},
		{"", repo, gitURL},
		{repo, repo, gitURL},
		{rootURL.String(), "", rootURL},
		{rootURL.String(), lfsURL.String(), lfsURL},
		{root, lfsURL.String(), lfsURL},
		{"", missing, missingURL},
		{"", missingURL.String(), missingURL},
	} {
		assert.Equal(t, tc.expected, lfs.DetermineEndpoint(tc.cloneURL, tc.lfsURL), "clone %q, LFS %q", tc.cloneURL, tc.lfsURL)
	}
}
