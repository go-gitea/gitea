// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"testing"

	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/json"
	"gitea.dev/modules/structs"
	"gitea.dev/services/contexttest"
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
}

func TestPullRequest_APIFormatIncludesStackTrunk(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	assert.NoError(t, pr.LoadIssue(t.Context()))
	assert.NoError(t, pr.LoadAttributes(t.Context()))
	stack := &issues_model.PullRequestStack{RepoID: 1, TrunkBranch: "master", State: issues_model.StackStateOpen, Revision: 1, CreatedByID: 1}
	_, err := db.GetEngine(t.Context()).Insert(stack)
	assert.NoError(t, err)
	_, err = db.GetEngine(t.Context()).Insert(
		&issues_model.StackEntry{StackID: stack.ID, PullRequestID: pr.ID, Position: 1, HeadSHA: "layer-head"},
		&issues_model.StackBranchClaim{StackID: stack.ID, PullRequestID: pr.ID, BranchKey: issues_model.StackBranchKey(1, pr.HeadBranch)},
	)
	assert.NoError(t, err)

	converted := ToAPIPullRequest(t.Context(), pr, nil)
	assert.NotNil(t, converted.Stack)
	assert.Equal(t, stack.ID, converted.Stack.Number)
	assert.Equal(t, 1, converted.Stack.Size)
	assert.Equal(t, 1, converted.Stack.Position)
	assert.Equal(t, "master", converted.Stack.Base.Ref)
	assert.NotEmpty(t, converted.Stack.Base.Sha)
	assert.Equal(t, "master", converted.Base.Ref)

	diff := &gitdiff.DiffCommonOptions{
		BeforeCommitID: "65f1bf27bc3bf70f64657658635e66094edbcb4d",
		AfterCommitID:  "62fb502a7172d4453f0322a2cc85bddffa57f07a",
	}
	require.NotEqual(t, converted.MergeBase, diff.BeforeCommitID)
	require.NotEqual(t, converted.Head.Sha, diff.AfterCommitID)
	notification := ToAPIPullRequestForNotificationWithDiff(t.Context(), pr, diff)
	require.NotNil(t, notification)
	assert.Equal(t, diff.BeforeCommitID, notification.MergeBase)
	assert.Equal(t, diff.AfterCommitID, notification.Head.Sha)
	assert.Equal(t, new(2), notification.ChangedFiles)
	assert.Equal(t, new(4), notification.Additions)
	assert.Equal(t, new(1), notification.Deletions)

	upper := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 1})
	_, err = db.GetEngine(t.Context()).Insert(
		&issues_model.StackEntry{StackID: stack.ID, PullRequestID: upper.ID, ParentPullRequestID: pr.ID, Position: 2, HeadSHA: "upper-head"},
		&issues_model.StackBranchClaim{StackID: stack.ID, PullRequestID: upper.ID, BranchKey: issues_model.StackBranchKey(1, upper.HeadBranch)},
	)
	require.NoError(t, err)
	full, err := ToAPIPullRequestStack(t.Context(), stack, nil)
	require.NoError(t, err)
	require.Len(t, full.Entries, 2)
	for i, entry := range full.Entries {
		require.NotNil(t, entry.PullRequest)
		require.NotNil(t, entry.PullRequest.Stack)
		assert.Equal(t, i+1, entry.PullRequest.Stack.Position)
		assert.Equal(t, 2, entry.PullRequest.Stack.Size)
		assert.Equal(t, converted.Stack.Base, entry.PullRequest.Stack.Base)
	}
	assert.Equal(t, pr.Index, full.Entries[1].ParentPullRequest)

	_, err = db.GetEngine(t.Context()).Where("stack_id = ?", stack.ID).Delete(new(issues_model.StackBranchClaim))
	assert.NoError(t, err)
	converted = ToAPIPullRequest(t.Context(), pr, nil)
	assert.Nil(t, converted.Stack)
	full, err = ToAPIPullRequestStack(t.Context(), stack, nil)
	require.NoError(t, err)
	for _, entry := range full.Entries {
		require.NotNil(t, entry.PullRequest)
		assert.Nil(t, entry.PullRequest.Stack)
	}

	merged := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 1})
	assert.NoError(t, merged.LoadIssue(t.Context()))
	assert.NoError(t, merged.LoadAttributes(t.Context()))
	history := &issues_model.PullRequestStack{RepoID: 1, TrunkBranch: "deleted-trunk", State: issues_model.StackStateComplete, Revision: 2, CreatedByID: 1}
	_, err = db.GetEngine(t.Context()).Insert(history)
	assert.NoError(t, err)
	_, err = db.GetEngine(t.Context()).Insert(
		&issues_model.StackEntry{StackID: history.ID, PullRequestID: merged.ID, Position: 1, HeadSHA: "merged-head", LandedCommitSHA: "landed-sha"},
		&issues_model.StackBranchClaim{StackID: history.ID, PullRequestID: merged.ID, BranchKey: "historical-claim"},
	)
	assert.NoError(t, err)
	converted = ToAPIPullRequest(t.Context(), merged, nil)
	require.NotNil(t, converted.Stack)
	assert.Equal(t, "deleted-trunk", converted.Stack.Base.Ref)
	assert.Equal(t, "landed-sha", converted.Stack.Base.Sha)
	full, err = ToAPIPullRequestStack(t.Context(), stack, nil)
	require.NoError(t, err)
	assert.Nil(t, full.Entries[0].PullRequest.Stack)
	require.NotNil(t, full.Entries[1].PullRequest.Stack)
	assert.Equal(t, history.ID, full.Entries[1].PullRequest.Stack.Number)
	assert.Equal(t, "landed-sha", full.Entries[1].PullRequest.Stack.Base.Sha)
}

func TestStackOperationEmptyJournalJSON(t *testing.T) {
	converted := ToAPIPullRequestStackOperation(&issues_model.StackOperation{ID: 1})
	_, err := json.Marshal(converted)
	require.NoError(t, err)
	assert.Nil(t, converted.Journal)
}

func TestPullRequestStackPublicOnlyToken(t *testing.T) {
	unittest.PrepareTestEnv(t)
	ctx, _ := contexttest.MockAPIContext(t, "user2/repo1/pulls/3")
	contexttest.LoadUser(t, ctx, 1)
	contexttest.LoadRepo(t, ctx, 1)
	ctx.Doer.ExtDoerData = user_model.NewTokenExtDoerData("", 0, auth_model.AccessTokenScopePublicOnly)
	pr := unittest.AssertExistsAndLoadBean(t, &issues_model.PullRequest{ID: 2})
	stack := &issues_model.PullRequestStack{RepoID: 10, TrunkBranch: "master", State: issues_model.StackStateOpen, Revision: 1}
	require.NoError(t, db.Insert(ctx, stack))
	require.NoError(t, db.Insert(ctx,
		&issues_model.StackEntry{StackID: stack.ID, PullRequestID: pr.ID, Position: 1},
		&issues_model.StackEntry{StackID: stack.ID, PullRequestID: 3, Position: 2, ParentPullRequestID: pr.ID},
		&issues_model.StackBranchClaim{StackID: stack.ID, PullRequestID: pr.ID, BranchKey: issues_model.StackBranchKey(pr.HeadRepoID, pr.HeadBranch)},
	))
	for _, ownerID := range []int64{13, 12} {
		_, err := db.GetEngine(ctx).ID(ownerID).Cols("visibility").Update(&user_model.User{Visibility: structs.VisibleTypeLimited})
		require.NoError(t, err)
		converted := ToAPIPullRequest(ctx, pr, ctx.Doer)
		require.NotNil(t, converted)
		assert.Nil(t, converted.Stack, "hidden member and trunk repositories must not appear through another PR")
		payload := ToPayloadPullRequest(ctx, pr, ctx.Doer)
		require.NotNil(t, payload)
		assert.Nil(t, payload.Stack, "webhook conversion retains the doer stack visibility checks")
		trusted := ToAPIPullRequestForNotification(ctx, pr)
		require.NotNil(t, trusted.Stack)
		_, err = db.GetEngine(ctx).ID(ownerID).Cols("visibility").Update(&user_model.User{Visibility: structs.VisibleTypePublic})
		require.NoError(t, err)
	}
	ctx.Doer.ExtDoerData = nil
	converted := ToAPIPullRequest(ctx, pr, ctx.Doer)
	require.NotNil(t, converted.Stack)
}
