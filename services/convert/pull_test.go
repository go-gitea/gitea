// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"testing"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/structs"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPullRequest_APIFormat(t *testing.T) {
	// with HeadRepo
	assert.NoError(t, unittest.PrepareTestDatabase())
	headRepo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 1})
	assert.NoError(t, pr.LoadAttributes(t.Context()))
	assert.NoError(t, pr.LoadIssue(t.Context()))
	apiPullRequest := ToAPIPullRequest(t.Context(), pr, nil)
	assert.NotNil(t, apiPullRequest)
	assert.Equal(t, &structs.PRBranchInfo{
		Name:       "branch1",
		Ref:        "refs/pull/2/head",
		Sha:        "4a357436d925b5c974181ff12a994538ddc5a269",
		RepoID:     1,
		Repository: ToRepo(t.Context(), headRepo, access_model.Permission{AccessMode: perm.AccessModeRead}),
	}, apiPullRequest.Head)

	// withOut HeadRepo
	pr = unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 1})
	assert.NoError(t, pr.LoadIssue(t.Context()))
	assert.NoError(t, pr.LoadAttributes(t.Context()))
	// simulate fork deletion
	pr.HeadRepo = nil
	pr.HeadRepoID = 100000
	apiPullRequest = ToAPIPullRequest(t.Context(), pr, nil)
	assert.NotNil(t, apiPullRequest)
	assert.Nil(t, apiPullRequest.Head.Repository)
	assert.EqualValues(t, -1, apiPullRequest.Head.RepoID)

	apiPullRequests, err := ToAPIPullRequests(t.Context(), pr.BaseRepo, access_model.PermissionNoAccess(), []*issues_model.PullRequest{pr}, nil)
	assert.NoError(t, err)
	assert.Len(t, apiPullRequests, 1)
	assert.NotNil(t, apiPullRequests[0])
	assert.Nil(t, apiPullRequests[0].Head.Repository)
	assert.EqualValues(t, -1, apiPullRequests[0].Head.RepoID)

	pr = unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	assert.NoError(t, pull_model.ScheduleAutoMerge(t.Context(), doer, pr.ID, repo_model.MergeStyleSquash, "the title\n\nthe body", false))
	expected := &structs.PullRequestAutoMerge{
		EnabledBy:     ToUser(t.Context(), doer, nil),
		MergeMethod:   "squash",
		CommitTitle:   "the title",
		CommitMessage: "the body",
	}
	assert.Equal(t, expected, ToAPIPullRequest(t.Context(), pr, nil).AutoMerge)
	apiPullRequests, err = ToAPIPullRequests(t.Context(), pr.BaseRepo, access_model.PermissionNoAccess(), []*issues_model.PullRequest{pr}, nil)
	assert.NoError(t, err)
	assert.Equal(t, expected, apiPullRequests[0].AutoMerge)

	t.Run("UnrelatedHistories", func(t *testing.T) {
		pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
		require.NoError(t, pr.LoadAttributes(t.Context()))
		pr.MergeBase = ""
		pr.Status = issues_model.PullRequestStatusUnrelated
		require.NoError(t, git.ForceFastImport(t.Context(), headRepo, []git.FastImportCommit{
			{Ref: git.BranchPrefix + pr.HeadBranch, Files: []git.FastImportFile{{Path: "first.txt", Content: "first\n"}}},
			{Ref: git.BranchPrefix + pr.HeadBranch, Parent: ":1", Files: []git.FastImportFile{{Path: "second.txt", Content: "second\n"}}},
		}))
		apiPullRequest := ToAPIPullRequest(t.Context(), pr, nil)
		require.NotNil(t, apiPullRequest)
		assert.Equal(t, 2, *apiPullRequest.ChangedFiles)
		assert.Equal(t, 2, *apiPullRequest.Additions)
		assert.Zero(t, *apiPullRequest.Deletions)
	})
}
