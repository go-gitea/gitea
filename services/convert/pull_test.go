// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"testing"

	git_model "gitea.dev/models/git"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/commitstatus"
	"gitea.dev/modules/git"
	"gitea.dev/modules/structs"
	"gitea.dev/services/gitdiff"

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
	doer := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 1})
	headSHA := git.MustIDFromString("4a357436d925b5c974181ff12a994538ddc5a269")
	require.NoError(t, git_model.NewCommitStatus(t.Context(), git_model.NewCommitStatusOptions{
		Repo: headRepo, Creator: doer, SHA: headSHA,
		CommitStatus: &git_model.CommitStatus{Context: "ci", State: commitstatus.CommitStatusSuccess},
	}))
	require.NoError(t, git_model.NewCommitStatus(t.Context(), git_model.NewCommitStatusOptions{
		Repo: headRepo, Creator: user_model.NewActionsUser(), SHA: headSHA,
		CommitStatus: &git_model.CommitStatus{Context: "ci (workflow_dispatch)", State: commitstatus.CommitStatusFailure},
	}))
	apiPullRequest := ToAPIPullRequest(t.Context(), pr, nil)
	assert.NotNil(t, apiPullRequest)
	assert.Equal(t, new(commitstatus.CommitStatusSuccess), apiPullRequest.StatusCheckState)
	assert.Equal(t, &structs.PRBranchInfo{
		Name:       "branch1",
		Ref:        "refs/pull/2/head",
		Sha:        headSHA.String(),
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

	apiPullRequests, err := ToAPIPullRequests(t.Context(), pr.BaseRepo, access_model.PermissionNoAccess(), []*issues_model.PullRequest{pr, pr}, nil)
	assert.NoError(t, err)
	assert.Len(t, apiPullRequests, 2)
	assert.NotNil(t, apiPullRequests[0])
	assert.Nil(t, apiPullRequests[0].Head.Repository)
	assert.EqualValues(t, -1, apiPullRequests[0].Head.RepoID)
	assert.Equal(t, new(commitstatus.CommitStatusSuccess), apiPullRequests[1].StatusCheckState)

	pr = unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	pr.Flow, pr.Index = issues_model.PullRequestFlowAGit, 100000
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
	assert.Equal(t, "refs/pull/100000/head", apiPullRequests[0].Head.Ref)
}

func TestToChangedBinaryFile(t *testing.T) {
	assert.Equal(t, "changed", ToChangedFile(&gitdiff.DiffFile{
		Type:  gitdiff.DiffFileChange,
		IsBin: true,
	}, &repo_model.Repository{}, "").Status)
}
