// Copyright 2017 Gitea. All rights reserved.
// SPDX-License-Identifier: MIT

package git_test

import (
	"fmt"
	"testing"
	"time"

	"gitea.dev/models/db"
	git_model "gitea.dev/models/git"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/commitstatus"
	"gitea.dev/modules/git"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetCommitStatuses(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	sha1 := "1234123412341234123412341234123412341234" // the mocked commit ID in test fixtures

	t.Run("CommitStatusOptions", func(t *testing.T) {
		statuses, maxResults, err := db.FindAndCount[git_model.CommitStatus](t.Context(), &git_model.CommitStatusOptions{
			ListOptions: db.ListOptions{Page: 1, PageSize: 50},
			RepoID:      repo1.ID,
			SHA:         sha1,
		})
		assert.NoError(t, err)
		assert.Equal(t, 5, int(maxResults))
		var indexes []int64
		for _, status := range statuses {
			indexes = append(indexes, status.Index)
		}
		assert.Equal(t, []int64{5, 4, 3, 2, 1}, indexes)
		assert.Equal(t, "deploy/awesomeness", statuses[0].Context)
		assert.Equal(t, commitstatus.CommitStatusError, statuses[0].State)
		assert.Equal(t, "https://try.gitea.io/api/v1/repos/user2/repo1/statuses/1234123412341234123412341234123412341234", statuses[0].APIURL(t.Context()))

		statuses, maxResults, err = db.FindAndCount[git_model.CommitStatus](t.Context(), &git_model.CommitStatusOptions{
			ListOptions: db.ListOptions{Page: 2, PageSize: 50},
			RepoID:      repo1.ID,
			SHA:         sha1,
		})
		assert.NoError(t, err)
		assert.Equal(t, 5, int(maxResults))
		assert.Empty(t, statuses)
	})

	t.Run("GetCountLatestCommitStatus", func(t *testing.T) {
		commitStatuses, err := git_model.GetLatestCommitStatus(t.Context(), repo1.ID, sha1, db.ListOptions{
			Page:     1,
			PageSize: 2,
		})
		assert.NoError(t, err)
		assert.Len(t, commitStatuses, 2)
		assert.Equal(t, commitstatus.CommitStatusFailure, commitStatuses[0].State)
		assert.Equal(t, "ci/awesomeness", commitStatuses[0].Context)
		assert.Equal(t, commitstatus.CommitStatusError, commitStatuses[1].State)
		assert.Equal(t, "deploy/awesomeness", commitStatuses[1].Context)

		count, err := git_model.CountLatestCommitStatus(t.Context(), repo1.ID, sha1)
		assert.NoError(t, err)
		assert.EqualValues(t, 3, count)
	})

	t.Run("GetLatestCommitStatusForRepoCommitIDs", func(t *testing.T) {
		commitIDs := []string{sha1}
		// SQLite has a limit of 1000 for WHERE expression variables per query, use a larger slice to test
		for i := range 2000 {
			commitIDs = append(commitIDs, fmt.Sprintf("%040x", i+1))
		}
		statuses, err := git_model.GetLatestCommitStatusForRepoCommitIDs(t.Context(), repo1.ID, commitIDs)
		assert.NoError(t, err)
		assert.Len(t, statuses[sha1], 3)
		latestIndexes := make(map[string]int64)
		for _, status := range statuses[sha1] {
			latestIndexes[status.Context] = status.Index
		}
		assert.Equal(t, map[string]int64{
			"ci/awesomeness":     4,
			"cov/awesomeness":    3,
			"deploy/awesomeness": 5,
		}, latestIndexes)
	})

	t.Run("GetLatestCommitStatusForRepoAndSHAsEmpty", func(t *testing.T) {
		assert.NoError(t, git_model.UpdateCommitStatusSummary(t.Context(), repo1.ID, sha1))
		statuses, err := git_model.GetLatestCommitStatusForRepoAndSHAs(t.Context(), nil)
		assert.NoError(t, err)
		assert.Empty(t, statuses)
	})
}

func Test_CalcCommitStatus(t *testing.T) {
	kases := []struct {
		statuses commitstatus.CommitStatusStates
		expected commitstatus.CommitStatusState
	}{
		{
			statuses: commitstatus.CommitStatusStates{commitstatus.CommitStatusPending},
			expected: commitstatus.CommitStatusPending,
		},
		{
			statuses: commitstatus.CommitStatusStates{commitstatus.CommitStatusSuccess, commitstatus.CommitStatusPending},
			expected: commitstatus.CommitStatusPending,
		},
		{
			statuses: commitstatus.CommitStatusStates{commitstatus.CommitStatusSuccess, commitstatus.CommitStatusPending, commitstatus.CommitStatusSuccess},
			expected: commitstatus.CommitStatusPending,
		},
		{
			statuses: commitstatus.CommitStatusStates{commitstatus.CommitStatusError, commitstatus.CommitStatusPending, commitstatus.CommitStatusSuccess},
			expected: commitstatus.CommitStatusFailure,
		},
		{
			statuses: commitstatus.CommitStatusStates{commitstatus.CommitStatusWarning, commitstatus.CommitStatusPending, commitstatus.CommitStatusSuccess},
			expected: commitstatus.CommitStatusFailure,
		},
		{
			statuses: commitstatus.CommitStatusStates{commitstatus.CommitStatusSuccess, commitstatus.CommitStatusSuccess, commitstatus.CommitStatusSuccess},
			expected: commitstatus.CommitStatusSuccess,
		},
		{
			statuses: commitstatus.CommitStatusStates{commitstatus.CommitStatusFailure, commitstatus.CommitStatusError, commitstatus.CommitStatusWarning},
			expected: commitstatus.CommitStatusFailure,
		},
	}

	for _, kase := range kases {
		statuses := make([]*git_model.CommitStatus, len(kase.statuses))
		for i, state := range kase.statuses {
			statuses[i] = &git_model.CommitStatus{State: state}
		}
		assert.Equal(t, &git_model.CommitStatus{State: kase.expected}, git_model.CalcCommitStatus(statuses), "statuses: %v", statuses)
	}

	t.Run("TargetURL", func(t *testing.T) {
		for _, kase := range []struct {
			linked, other commitstatus.CommitStatusState
		}{
			{commitstatus.CommitStatusFailure, commitstatus.CommitStatusSuccess},
			{commitstatus.CommitStatusError, commitstatus.CommitStatusSuccess},
			{commitstatus.CommitStatusRunning, commitstatus.CommitStatusSuccess},
			{commitstatus.CommitStatusFailure, commitstatus.CommitStatusWarning},
			{commitstatus.CommitStatusSuccess, commitstatus.CommitStatusSkipped},
		} {
			linked := &git_model.CommitStatus{State: kase.linked, TargetURL: "https://example.com/linked"}
			other := &git_model.CommitStatus{State: kase.other, TargetURL: "https://example.com/other"}
			for _, statuses := range [][]*git_model.CommitStatus{{linked, other}, {other, linked}} {
				assert.Equal(t, linked.TargetURL, git_model.CalcCommitStatus(statuses).TargetURL, "linked: %s, other: %s", kase.linked, kase.other)
			}
		}

		failed := &git_model.CommitStatus{State: commitstatus.CommitStatusFailure}
		passed := &git_model.CommitStatus{State: commitstatus.CommitStatusSuccess, TargetURL: "https://example.com/passed"}
		assert.Empty(t, git_model.CalcCommitStatus([]*git_model.CommitStatus{failed, passed}).TargetURL)
	})
}

func TestFindRepoRecentCommitStatusContexts(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	repo2 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	gitRepo, err := git.OpenRepository(t.Context(), repo2)
	assert.NoError(t, err)
	defer gitRepo.Close()

	commit, err := gitRepo.GetBranchCommit(t.Context(), repo2.DefaultBranch)
	assert.NoError(t, err)

	defer func() {
		_, err := db.DeleteByBean(t.Context(), &git_model.CommitStatus{
			RepoID:    repo2.ID,
			CreatorID: user2.ID,
			SHA:       commit.ID.String(),
		})
		assert.NoError(t, err)
	}()

	for _, state := range []commitstatus.CommitStatusState{commitstatus.CommitStatusFailure, commitstatus.CommitStatusSuccess} {
		err = git_model.NewCommitStatus(t.Context(), git_model.NewCommitStatusOptions{
			Repo:    repo2,
			Creator: user2,
			SHA:     commit.ID,
			CommitStatus: &git_model.CommitStatus{
				State:     state,
				TargetURL: "https://example.com/tests/",
				Context:   "compliance/lint-backend",
			},
		})
		assert.NoError(t, err)
	}

	contexts, err := git_model.FindRepoRecentCommitStatusContexts(t.Context(), repo2.ID, time.Hour)
	assert.NoError(t, err)
	if assert.Len(t, contexts, 1) {
		assert.Equal(t, "compliance/lint-backend", contexts[0])
	}
}

func TestCommitStatusesApplyDoerPermission(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())

	// repo4 is public and has the actions unit, repo2 is private and owned by someone else
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 4})
	otherRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})

	visibleURL := repo.Link() + "/actions/runs/1/jobs/1"
	statuses := []*git_model.CommitStatus{
		{
			RepoID:    repo.ID,
			TargetURL: visibleURL,
		},
		{
			RepoID:    otherRepo.ID,
			TargetURL: otherRepo.Link() + "/actions/runs/1/jobs/1",
		},
		{
			RepoID:    repo.ID,
			TargetURL: "https://mycicd.org/1",
		},
	}

	git_model.CommitStatusesApplyDoerPermission(cache.WithCacheContext(t.Context()), doer, statuses)
	assert.Equal(t, visibleURL, statuses[0].TargetURL)
	assert.Empty(t, statuses[1].TargetURL)
	assert.Equal(t, "https://mycicd.org/1", statuses[2].TargetURL)
	assert.NotNil(t, statuses[0].Repo)
	assert.Same(t, statuses[0].Repo, statuses[2].Repo)
}

func TestCommitStatusUnsafeTargetURL(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	status := &git_model.CommitStatus{RepoID: 1, SHA: "1234123412341234123412341234123412341234", Index: 6, State: commitstatus.CommitStatusSuccess, TargetURL: "javascript:alert(1)"}
	require.NoError(t, db.Insert(t.Context(), status))
	assert.Empty(t, unittest.AssertExistsAndLoadBean(t, &git_model.CommitStatus{ID: status.ID}).TargetURL)

	summary := &git_model.CommitStatusSummary{RepoID: 1, SHA: status.SHA, State: status.State, TargetURL: "javascript:alert(1)"}
	require.NoError(t, db.Insert(t.Context(), summary))
	assert.Empty(t, unittest.AssertExistsAndLoadBean(t, &git_model.CommitStatusSummary{ID: summary.ID}).TargetURL)
}
