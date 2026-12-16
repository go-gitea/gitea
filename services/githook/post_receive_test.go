// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package githook

import (
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/private"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPullRequestLinks(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: repo.OwnerID})
	ctx := newTestPreReceiveContext(t, repo, doer, private.HookOptions{})

	result := func(branch string) []private.HookPostReceiveBranchResult {
		commitID, err := ctx.GitRepo.GetBranchCommitID(t.Context(), branch)
		require.NoError(t, err)
		opts := *ctx.ReceiveOptions
		opts.HookOptions = private.HookOptions{
			UserID:       doer.ID,
			UserName:     doer.Name,
			OldCommitIDs: []string{commitID},
			NewCommitIDs: []string{commitID},
			RefFullNames: []git.RefName{git.RefNameFromBranch(branch)},
		}
		res, err := PullRequestLinks(t.Context(), &opts, false)
		require.NoError(t, err)
		return res.Results
	}

	assert.Equal(t, []private.HookPostReceiveBranchResult{{}}, result(repo.DefaultBranch))
	res, err := PullRequestLinks(t.Context(), ctx.ReceiveOptions, true)
	require.NoError(t, err)
	assert.Empty(t, res.Results)
	assert.Equal(t, []private.HookPostReceiveBranchResult{{
		Message: true,
		Branch:  "branch2",
		URL:     repo.HTMLURL() + "/pulls/3",
	}}, result("branch2"))
	assert.Equal(t, []private.HookPostReceiveBranchResult{{
		Message: true,
		Create:  true,
		Branch:  "feature/1",
		URL:     repo.HTMLURL() + "/pulls/new/feature/1",
	}}, result("feature/1"))
}
