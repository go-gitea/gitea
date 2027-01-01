// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	system_model "gitea.dev/models/system"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git/gitrepo"
	"gitea.dev/modules/timeutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/builder"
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
	assert.False(t, maintainGitRepository(cancelledCtx, repo, false, false))
	unittest.AssertNotExistsBean(t, notice, failed)

	require.NoError(t, maintainRepository(t.Context(), repo, false))
	for _, lock := range locks {
		assert.NoFileExists(t, lock)
	}
	unittest.AssertExistsAndLoadBean(t, notice, failed)
}

func TestRepackWithBackoff(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	errRepack := errors.New("repack failed")
	runs := 0
	repack := func(isWiki bool, result error) error {
		return repackWithBackoff(t.Context(), 1, isWiki, func() error {
			runs++
			unittest.AssertCountByCond(t, "repo_repack_attempt", builder.Eq{"repo_id": 1, "is_wiki": isWiki}, 1) // recorded before running
			return result
		})
	}

	require.ErrorIs(t, repack(false, errRepack), errRepack)
	require.NoError(t, repack(false, nil))
	assert.Equal(t, 1, runs) // not retried yet

	require.NoError(t, repack(true, nil)) // the wiki is independent
	assert.Equal(t, 2, runs)
	unittest.AssertCountByCond(t, "repo_repack_attempt", builder.Eq{"repo_id": 1}, 1)

	_, err := db.GetEngine(t.Context()).Where("repo_id = ?", 1).NoAutoTime().Cols("created_unix").
		Update(&repo_model.RepoRepackAttempt{CreatedUnix: timeutil.TimeStampNow().AddDuration(-25 * time.Hour)})
	require.NoError(t, err)
	require.NoError(t, repack(false, nil))
	assert.Equal(t, 3, runs)
	unittest.AssertCountByCond(t, "repo_repack_attempt", builder.Eq{"repo_id": 1}, 0)
}
