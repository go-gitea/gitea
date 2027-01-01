// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package githook

import (
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	"gitea.dev/modules/private"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPullRequestLinks(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	gitRepo, err := git.OpenRepository(t.Context(), repo)
	require.NoError(t, err)
	defer gitRepo.Close()

	result := func(branch string, wasEmpty bool) []private.HookPostReceiveBranchResult {
		commitID, err := gitRepo.GetBranchCommitID(t.Context(), branch)
		require.NoError(t, err)
		res, err := PullRequestLinks(t.Context(), &ReceiveOptions{
			Repo:         repo,
			OldCommitIDs: []string{commitID},
			NewCommitIDs: []string{commitID},
			RefFullNames: []git.RefName{git.RefNameFromBranch(branch)},
		}, wasEmpty)
		require.NoError(t, err)
		return res.Results
	}

	assert.Equal(t, []private.HookPostReceiveBranchResult{{}}, result(repo.DefaultBranch, false))
	assert.Empty(t, result("feature/1", true))
	assert.Equal(t, []private.HookPostReceiveBranchResult{{
		Message: true,
		Branch:  "branch2",
		URL:     repo.HTMLURL() + "/pulls/3",
	}}, result("branch2", false))
	assert.Equal(t, []private.HookPostReceiveBranchResult{{
		Message: true,
		Create:  true,
		Branch:  "feature/1",
		URL:     repo.HTMLURL() + "/pulls/new/feature/1",
	}}, result("feature/1", false))

	repo.IsArchived = true
	assert.Empty(t, result("feature/1", false))
}
