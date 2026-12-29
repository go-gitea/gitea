// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package languagestats

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

func TestRepository_GetLanguageStatsExcludeOnly(t *testing.T) {
	// A repository containing only excluded (data) languages reports no stats,
	// instead of falling back to 100% of the first excluded language.
	repoPath := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "core.autocrlf=false"}, args...)...)
		cmd.Dir = repoPath
		out, err := cmd.Output()
		require.NoError(t, err)
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(repoPath, "schema.sql"), []byte("SELECT 1;\n"), 0o644))
	runGit("add", "schema.sql")
	runGit("commit", "-qm", "sql only")
	head := runGit("rev-parse", "HEAD")

	gitRepo, err := git.OpenRepositoryLocal(t.Context(), repoPath)
	require.NoError(t, err)
	defer gitRepo.Close()

	stats, err := GetLanguageStats(t.Context(), gitRepo, head)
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
