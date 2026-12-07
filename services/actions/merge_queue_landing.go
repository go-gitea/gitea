// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"context"
	"fmt"

	actions_model "gitea.dev/models/actions"
	repo_model "gitea.dev/models/repo"
	unit_model "gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	actions_module "gitea.dev/modules/actions"
	"gitea.dev/modules/git"
	"gitea.dev/modules/json"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	webhook_module "gitea.dev/modules/webhook"
)

// DispatchMergeQueueLanding runs a merge queue's landing workflow and returns the run. Like pull_request_target, the
// workflow is read from the base commit, never from the commits being landed, which the job only checks out.
// Unlike other events it creates no commit statuses and triggers nothing else. Only its own checks return classified
// errors, whose messages are safe to show; the others may name other repositories.
func DispatchMergeQueueLanding(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, workflowName string, payload *api.MergeGroupPayload) (int64, error) {
	if unit_model.TypeActions.UnitGlobalDisabled() {
		return 0, util.NewInvalidArgumentErrorf("actions are disabled")
	}
	if err := repo.LoadUnits(ctx); err != nil {
		return 0, err
	} else if !repo.UnitEnabled(ctx, unit_model.TypeActions) {
		return 0, util.NewInvalidArgumentErrorf("actions are disabled in the repository")
	} else if repo.MustGetUnit(ctx, unit_model.TypeActions).ActionsConfig().IsWorkflowDisabled(workflowName) {
		return 0, util.NewInvalidArgumentErrorf("workflow %s is disabled", workflowName)
	}
	gitRepo, closer, err := git.RepositoryFromContextOrOpen(ctx, repo)
	if err != nil {
		return 0, err
	}
	defer closer.Close()
	group := payload.MergeGroup
	baseCommit, err := gitRepo.GetCommit(ctx, group.BaseSHA)
	if err != nil {
		return 0, fmt.Errorf("DispatchMergeQueueLanding: %v", err)
	}
	headCommit, err := gitRepo.GetCommit(ctx, group.HeadSHA)
	if err != nil {
		return 0, fmt.Errorf("DispatchMergeQueueLanding: %v", err)
	}
	workflows, _, _, _, err := actions_module.DetectWorkflows(ctx, gitRepo, baseCommit, webhook_module.HookEventMergeGroup, payload, false)
	if err != nil {
		return 0, fmt.Errorf("DispatchMergeQueueLanding: %v", err)
	}
	var dwf *actions_module.DetectedWorkflow
	for _, wf := range workflows {
		if wf.EntryName == workflowName {
			dwf = wf
		}
	}
	if dwf == nil {
		return 0, util.NewNotExistErrorf("workflow %s on %s does not run on merge_group %s", workflowName, group.BaseRef, payload.Action)
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return 0, err
	}
	run := &actions_model.ActionRun{
		Title:             headCommit.MessageTitle(),
		RepoID:            repo.ID,
		Repo:              repo,
		OwnerID:           repo.OwnerID,
		WorkflowID:        dwf.EntryName,
		TriggerUserID:     doer.ID,
		TriggerUser:       doer,
		Ref:               group.HeadRef,
		CommitSHA:         group.HeadSHA,
		Event:             webhook_module.HookEventMergeGroup,
		EventPayload:      string(encoded),
		TriggerEvent:      dwf.TriggerEvent.Name,
		Status:            actions_model.StatusWaiting,
		WorkflowRepoID:    repo.ID,
		WorkflowCommitSHA: dwf.SourceCommitSHA,
		WorkflowRef:       group.BaseRef,
	}
	if err := validateCalledWorkflows(ctx, run, dwf.Content); err != nil {
		return 0, fmt.Errorf("DispatchMergeQueueLanding: %v", err)
	}
	if err := PrepareRunAndInsert(ctx, dwf.Content, run, nil); err != nil {
		return 0, fmt.Errorf("DispatchMergeQueueLanding: %v", err)
	}
	return run.ID, nil
}

// MergeQueueLandingPayload returns the payload of a run working for a merge queue landing, or nil.
func MergeQueueLandingPayload(run *actions_model.ActionRun) *api.MergeGroupPayload {
	if run.Event != webhook_module.HookEventMergeGroup {
		return nil
	}
	var payload api.MergeGroupPayload
	if err := json.Unmarshal([]byte(run.EventPayload), &payload); err != nil || payload.Action != api.HookMergeGroupLandingRequested || payload.MergeGroup == nil {
		return nil
	}
	return &payload
}
