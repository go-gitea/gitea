// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package languagestats

import (
	"testing"

	"gitea.dev/modules/git"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepository_GetLanguageStats(t *testing.T) {
	repoPath := "../tests/repos/language_stats_repo"
	gitRepo, err := git.OpenRepositoryLocal(t.Context(), repoPath)
	require.NoError(t, err)
	defer gitRepo.Close()

	stats, err := GetLanguageStats(t.Context(), gitRepo, "8fee858da5796dfb37704761701bb8e800ad9ef3")
	require.NoError(t, err)

	assert.Equal(t, map[string]int64{
		"Python": 134,
		"Java":   112,
	}, stats)
}

func TestGetLanguageStatsDataOnly(t *testing.T) {
	repo, err := git.ForceFastImportWithInit(t.Context(), t.TempDir(), []git.FastImportCommand{
		{Ref: "refs/heads/main", Files: []git.FastImportFile{{Path: "schema.sql", Content: "SELECT 1;"}}},
	})
	require.NoError(t, err)
	gitRepo, err := git.OpenRepository(t.Context(), repo)
	require.NoError(t, err)
	defer gitRepo.Close()

	stats, err := GetLanguageStats(t.Context(), gitRepo, "main")
	require.NoError(t, err)
	assert.Empty(t, stats)
}

func TestMergeLanguageStats(t *testing.T) {
	assert.Equal(t, map[string]int64{
		"PHP":    1,
		"python": 10,
		"JAVA":   700,
	}, mergeLanguageStats(map[string]int64{
		"PHP":    1,
		"python": 10,
		"Java":   100,
		"java":   200,
		"JAVA":   400,
	}))
}
