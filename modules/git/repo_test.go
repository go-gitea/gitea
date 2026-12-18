// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package git

import (
	"path/filepath"
	"testing"

	"gitea.dev/modules/reqctx"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepoIsEmpty(t *testing.T) {
	emptyRepo2Path := filepath.Join(testReposDir, "repo2_empty")
	repo, err := OpenRepositoryLocal(t.Context(), emptyRepo2Path)
	assert.NoError(t, err)
	defer repo.Close()
	isEmpty, err := repo.IsEmpty(t.Context())
	assert.NoError(t, err)
	assert.True(t, isEmpty)
}

func TestOpenRepositoryFromContext(t *testing.T) {
	facade := mockRepository("repo2_empty")

	repo, err := OpenRepositoryFromContext(t.Context(), facade)
	require.NoError(t, err)
	require.NoError(t, repo.Close())
	assert.Nil(t, repo.LastCommitCache)

	t.Run("request", func(t *testing.T) {
		ctx := reqctx.NewRequestContextForTest(t)
		repo, err = OpenRepositoryFromContext(ctx, facade)
		require.NoError(t, err)
		require.NoError(t, repo.Close())
		sameRepo, err := OpenRepositoryFromContext(ctx, facade)
		require.NoError(t, err)
		defer sameRepo.Close()
		assert.Same(t, repo, sameRepo)
		assert.NotNil(t, sameRepo.LastCommitCache)
	})
	assert.Nil(t, repo.LastCommitCache)
}
