// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo_test

import (
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetUserFork(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	// User13 has repo 11 forked from repo10
	repo, err := repo_model.GetRepositoryByID(t.Context(), 10)
	assert.NoError(t, err)
	assert.NotNil(t, repo)
	repo, err = repo_model.GetUserFork(t.Context(), repo.ID, 13)
	assert.NoError(t, err)
	assert.NotNil(t, repo)

	repo, err = repo_model.GetRepositoryByID(t.Context(), 9)
	assert.NoError(t, err)
	assert.NotNil(t, repo)
	repo, err = repo_model.GetUserFork(t.Context(), repo.ID, 13)
	assert.NoError(t, err)
	assert.Nil(t, repo)
}

func TestGetBasePullRequestRepoForFork(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	newFork := func(base *repo_model.Repository) *repo_model.Repository {
		return &repo_model.Repository{
			ID:       11,
			IsFork:   true,
			ForkID:   999999,
			BaseRepo: base,
			Units:    []*repo_model.RepoUnit{{Type: unit.TypePullRequests}},
		}
	}

	nonFork := &repo_model.Repository{ID: 1}
	got, err := nonFork.GetBasePullRequestRepoForFork(t.Context())
	require.NoError(t, err)
	assert.Same(t, nonFork, got)

	activeBase := &repo_model.Repository{ID: 10, Units: []*repo_model.RepoUnit{{Type: unit.TypePullRequests}}}
	fork := newFork(activeBase)
	got, err = fork.GetBasePullRequestRepoForFork(t.Context())
	require.NoError(t, err)
	assert.Same(t, activeBase, got)

	archivedBase := &repo_model.Repository{ID: 10, IsArchived: true, Units: []*repo_model.RepoUnit{{Type: unit.TypePullRequests}}}
	fork = newFork(archivedBase)
	got, err = fork.GetBasePullRequestRepoForFork(t.Context())
	require.NoError(t, err)
	assert.Same(t, fork, got)

	noPullsBase := &repo_model.Repository{ID: 10, Units: []*repo_model.RepoUnit{{Type: unit.TypeCode}}}
	fork = newFork(noPullsBase)
	got, err = fork.GetBasePullRequestRepoForFork(t.Context())
	require.NoError(t, err)
	assert.Same(t, fork, got)

	missingBaseFork := newFork(nil)
	got, err = missingBaseFork.GetBasePullRequestRepoForFork(t.Context())
	require.NoError(t, err)
	assert.Same(t, missingBaseFork, got)
}
