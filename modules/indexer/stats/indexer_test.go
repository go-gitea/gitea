// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package stats

import (
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/queue"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"

	_ "gitea.dev/models"
	_ "gitea.dev/models/actions"
	_ "gitea.dev/models/activities"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}

func TestIndexCommitContributions(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	monday := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	var commits []git.FastImportCommand
	for i := range 8 {
		commits = append(commits, git.FastImportCommand{
			Ref:       "refs/heads/main",
			Author:    &git.Signature{Name: "Author", Email: "User2@example.com", When: monday.AddDate(0, 0, i/2)},
			Committer: &git.Signature{Name: "Committer", Email: "user10@example.com", When: monday.AddDate(0, 0, 4)},
		})
	}
	commits = append(commits, git.FastImportCommand{
		Ref: "refs/heads/main", Author: &git.Signature{Name: "Unverified", Email: "user11@example.com", When: monday},
	})
	fixture, err := git.ForceFastImportWithInit(ctx, t.TempDir(), commits)
	require.NoError(t, err)
	gitRepo, err := git.OpenRepository(ctx, fixture)
	require.NoError(t, err)
	defer gitRepo.Close()
	head, err := gitRepo.GetBranchCommitID(ctx, "main")
	require.NoError(t, err)
	base, err := gitRepo.GetCommit(ctx, head+"~7")
	require.NoError(t, err)

	defer test.MockVariableValue(&setting.Service.EnableUserHeatmap, true)()
	require.NoError(t, repo_model.UpdateIndexerStatus(ctx, repo, repo_model.RepoIndexerTypeStats, head))
	missing, err := repo_model.GetUnindexedRepos(ctx, repo_model.RepoIndexerTypeStats, repo.ID, 0, 50)
	require.NoError(t, err)
	assert.Contains(t, missing, repo.ID)

	for _, tip := range []string{base.ID.String(), head, head} {
		require.NoError(t, indexCommitContributions(ctx, repo, gitRepo, tip))
	}
	missing, err = repo_model.GetUnindexedRepos(ctx, repo_model.RepoIndexerTypeStats, repo.ID, 0, 50)
	require.NoError(t, err)
	assert.NotContains(t, missing, repo.ID)
	unittest.AssertCount(t, &repo_model.CommitContribution{RepoID: repo.ID}, 8)
	for day := range 4 {
		unittest.AssertCount(t, &repo_model.CommitContribution{
			RepoID: repo.ID, UserID: 2, AuthorUnix: timeutil.TimeStamp(monday.AddDate(0, 0, day).Unix()),
		}, 2)
	}

	require.NoError(t, indexCommitContributions(ctx, repo, gitRepo, base.ID.String()))
	unittest.AssertCount(t, &repo_model.CommitContribution{RepoID: repo.ID}, 2)

	require.NoError(t, repo_model.UpdateIndexerStatus(ctx, repo, repo_model.RepoIndexerTypeCommits, strings.Repeat("a", len(head))))
	require.NoError(t, indexCommitContributions(ctx, repo, gitRepo, head))
	unittest.AssertCount(t, &repo_model.CommitContribution{RepoID: repo.ID}, 8)
}

func TestRepoStatsIndex(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.Service.EnableUserHeatmap, true)()
	// Only enqueue the repository under test during startup.
	_, err := db.GetEngine(t.Context()).Where("id <> ?", 1).Cols("is_empty").Update(&repo_model.Repository{IsEmpty: true})
	require.NoError(t, err)
	setting.CfgProvider, _ = setting.NewConfigProviderFromData("")

	setting.LoadQueueSettings()

	err = Init(&sync.WaitGroup{})
	assert.NoError(t, err)

	repo, err := repo_model.GetRepositoryByID(t.Context(), 1)
	assert.NoError(t, err)

	err = UpdateRepoIndexer(repo)
	assert.NoError(t, err)

	assert.NoError(t, queue.GetManager().FlushAll(t.Context(), 5*time.Second))

	status, err := repo_model.GetIndexerStatus(t.Context(), repo, repo_model.RepoIndexerTypeStats)
	assert.NoError(t, err)
	assert.Equal(t, "65f1bf27bc3bf70f64657658635e66094edbcb4d", status.CommitSha)
	commits, err := repo_model.GetIndexerStatus(t.Context(), repo, repo_model.RepoIndexerTypeCommits)
	require.NoError(t, err)
	assert.Equal(t, status.CommitSha, commits.CommitSha)
	langs, err := repo_model.GetTopLanguageStats(t.Context(), repo, 5)
	assert.NoError(t, err)
	assert.Empty(t, langs)
}
