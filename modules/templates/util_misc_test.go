// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package templates

import (
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMirrorRemoteAddress(t *testing.T) {
	defer test.MockVariableValue(&setting.RepoRootPath, t.TempDir())()
	repo := &repo_model.Repository{ID: 1, OwnerName: "user", Name: "mirror"}
	require.NoError(t, git.InitRepository(t.Context(), repo, git.Sha1ObjectFormat.Name(), ""))

	cases := []struct {
		name, url string
		expected  remoteAddress
	}{
		{"password", "https://oauth2:secret@example.com/a/b.git", remoteAddress{Address: "https://example.com/a/b.git", Username: "oauth2", Password: "secret"}},
		{"token-username-empty-password", "https://secret:@example.com/a/b.git", remoteAddress{Address: "https://example.com/a/b.git", Password: "secret"}},
		{"token-username-x-oauth-basic", "https://secret:x-oauth-basic@example.com/a/b.git", remoteAddress{Address: "https://example.com/a/b.git", Password: "secret"}},
	}
	for _, c := range cases {
		require.NoError(t, git.ManagedRemoteAdd(t.Context(), repo, c.name, c.url))
		assert.Equal(t, c.expected, mirrorRemoteAddress(t.Context(), repo, c.name), c.name)
	}
}
