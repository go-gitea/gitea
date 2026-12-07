// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"testing"

	actions_model "gitea.dev/models/actions"
	git_model "gitea.dev/models/git"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/git"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/modules/util"
	webhook_module "gitea.dev/modules/webhook"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDispatchMergeQueueLanding(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	doer := repo.MustOwner(ctx)
	defer test.MockVariableValue(&EmitJobsIfReadyByRun, func(_runID int64) error { return nil })()

	const baseRef, candidateRef = "refs/heads/landing-base", "refs/heads/gitea-merge-queue/landing-candidate"
	workflow := func(job string) string {
		return `
on: {merge_group: {types: [landing_requested]}}
jobs: {` + job + `: {runs-on: linux, steps: [{run: echo done}]}}
`
	}
	require.NoError(t, git.ForceFastImport(ctx, repo, []git.FastImportCommit{
		{Ref: baseRef, Files: []git.FastImportFile{
			{Path: ".gitea/workflows/version.yml", Content: workflow("version")},
			{Path: ".gitea/workflows/queue.yml", Content: "on: merge_group\njobs: {check: {runs-on: linux, steps: [{run: echo done}]}}\n"},
		}},
		{Ref: candidateRef, Files: []git.FastImportFile{{Path: ".gitea/workflows/version.yml", Content: workflow("changed")}}},
	}))
	baseSHA, err := git.GetFullCommitID(ctx, repo, baseRef)
	require.NoError(t, err)
	candidateSHA, err := git.GetFullCommitID(ctx, repo, candidateRef)
	require.NoError(t, err)
	payload := &api.MergeGroupPayload{
		Action:     api.HookMergeGroupLandingRequested,
		MergeGroup: &api.MergeGroup{HeadSHA: candidateSHA, HeadRef: candidateRef, BaseSHA: baseSHA, BaseRef: baseRef, LandingID: 42},
	}

	_, err = DispatchMergeQueueLanding(ctx, doer, repo, "queue.yml", payload) // does not ask for landings
	require.ErrorIs(t, err, util.ErrNotExist)

	runID, err := DispatchMergeQueueLanding(ctx, doer, repo, "version.yml", payload)
	require.NoError(t, err)
	run := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRun{ID: runID})
	assert.Equal(t, webhook_module.HookEventMergeGroup, run.Event)
	assert.Equal(t, candidateSHA, run.CommitSHA)
	assert.Equal(t, baseSHA, run.WorkflowCommitSHA) // the workflow comes from the base, not from the commits being landed
	assert.EqualValues(t, 42, MergeQueueLandingPayload(run).MergeGroup.LandingID)
	unittest.AssertExistsAndLoadBean(t, &actions_model.ActionRunJob{RunID: runID, Name: "version"})
	unittest.AssertNotExistsBean(t, &git_model.CommitStatus{RepoID: repo.ID, SHA: candidateSHA})
}
