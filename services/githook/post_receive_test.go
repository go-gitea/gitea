// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package githook

import (
	"testing"

	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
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
}

func TestPullRequestLinksArchivedBaseRepo(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())

	baseRepo := &repo_model.Repository{
		ID:            10,
		OwnerID:       12,
		OwnerName:     "user12",
		Name:          "repo10",
		DefaultBranch: "master",
		IsArchived:    true,
		Units:         []*repo_model.RepoUnit{{Type: unit.TypePullRequests}},
	}
	forkRepo := &repo_model.Repository{
		ID:            11,
		OwnerID:       13,
		OwnerName:     "user13",
		Name:          "repo11",
		DefaultBranch: "master",
		IsFork:        true,
		ForkID:        baseRepo.ID,
		BaseRepo:      baseRepo,
		Units:         []*repo_model.RepoUnit{{Type: unit.TypePullRequests}},
	}

	res, err := PullRequestLinks(t.Context(), &ReceiveOptions{
		HookOptions: private.HookOptions{
			OldCommitIDs: []string{git.Sha1ObjectFormat.EmptyObjectID().String(), git.Sha1ObjectFormat.EmptyObjectID().String()},
			NewCommitIDs: []string{"1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222"},
			RefFullNames: []git.RefName{git.RefNameFromBranch("master"), git.RefNameFromBranch("feature")},
		},
		Repo: forkRepo,
	}, false)
	require.NoError(t, err)
	require.Len(t, res.Results, 2)
	// Pushing to the fork's default branch should not suggest a PR when baseRepo fell back to the fork itself
	assert.False(t, res.Results[0].Message)
	assert.Empty(t, res.Results[0].URL)
	// Pushing to a feature branch should suggest a PR on the fork
	assert.True(t, res.Results[1].Message)
	assert.True(t, res.Results[1].Create)
	assert.Equal(t, forkRepo.HTMLURL()+"/pulls/new/feature", res.Results[1].URL)
}
