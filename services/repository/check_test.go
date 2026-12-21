// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	repo_model "gitea.dev/models/repo"
	system_model "gitea.dev/models/system"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git/gitrepo"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMaintainRepository(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	repo := &repo_model.Repository{OwnerName: "owner", Name: t.Name()}
	repoPath := gitrepo.RepoLocalPath(repo)
	mtime := time.Now().Add(-2 * time.Hour)
	locks := []string{filepath.Join(repoPath, "HEAD.lock"), filepath.Join(gitrepo.RepoLocalPath(repo.WikiStorageRepo()), "HEAD.lock")}
	for _, lock := range locks {
		require.NoError(t, os.MkdirAll(filepath.Dir(lock), 0o755))
		require.NoError(t, os.WriteFile(lock, nil, 0o644))
		require.NoError(t, os.Chtimes(lock, mtime, mtime))
	}
	require.NoError(t, os.MkdirAll(filepath.Join(repoPath, "objects/pack/multi-pack-index"), 0o755))

	notice := &system_model.Notice{Type: system_model.NoticeRepository}
	failed := unittest.Cond("description LIKE ?", "Failed to maintain "+repo.LogString()+":%")

	cancelledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.False(t, maintainGitRepository(cancelledCtx, repo, false))
	unittest.AssertNotExistsBean(t, notice, failed)

	require.NoError(t, maintainRepository(t.Context(), repo, false))
	for _, lock := range locks {
		assert.NoFileExists(t, lock)
	}
	unittest.AssertExistsAndLoadBean(t, notice, failed)
}
