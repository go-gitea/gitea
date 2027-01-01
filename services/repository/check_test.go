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

func TestRunMaintenance(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	errWork := errors.New("work failed")
	runs := 0
	load := func(isWiki bool) *repo_model.RepoMaintenance {
		state, has, err := db.Get[repo_model.RepoMaintenance](t.Context(), builder.Eq{"repo_id": 1, "is_wiki": isWiki})
		require.NoError(t, err)
		require.True(t, has)
		return state
	}
	run := func(isWiki, force bool, result error) {
		err := runMaintenance(t.Context(), 1, isWiki, force, func() error {
			runs++
			state := load(isWiki) // recorded as unfinished before the work runs
			assert.Zero(t, state.FinishedUnix)
			assert.Empty(t, state.LastError)
			return result
		})
		require.ErrorIs(t, err, result)
	}
	setState := func(started, finished timeutil.TimeStamp, lastError string) {
		_, err := db.GetEngine(t.Context()).Where("repo_id = ?", 1).Cols("started_unix", "finished_unix", "last_error").
			Update(&repo_model.RepoMaintenance{StartedUnix: started, FinishedUnix: finished, LastError: lastError})
		require.NoError(t, err)
	}

	run(false, false, errWork)
	assert.Equal(t, "work failed", load(false).LastError)
	assert.NotZero(t, load(false).FinishedUnix)
	run(false, false, nil)
	assert.Equal(t, 1, runs) // a failed run is not retried yet
	run(true, false, nil)
	assert.Equal(t, 2, runs) // the wiki is independent
	run(false, true, nil)
	assert.Equal(t, 3, runs)
	assert.Empty(t, load(false).LastError)
	run(false, false, nil)
	assert.Equal(t, 4, runs) // no wait after a success

	now := timeutil.TimeStampNow()
	setState(now, 0, "")
	run(false, false, nil)
	assert.Equal(t, 4, runs) // an interrupted run is not retried yet
	setState(now.AddDuration(-25*time.Hour), now.AddDuration(-time.Hour), "work failed")
	run(false, false, nil)
	assert.Equal(t, 4, runs) // a long run waits from when it failed
	setState(now.AddDuration(-25*time.Hour), 0, "")
	run(false, false, nil)
	assert.Equal(t, 5, runs)
}
