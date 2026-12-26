// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package actions

import (
	"testing"

	"gitea.dev/models/perm"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestForkPullRequestPolicy(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	_, err := InsertVariable(ctx, BelongingScopeGlobal(), "FORK_GLOBAL_VAR", "global", "")
	require.NoError(t, err)
	_, err = InsertVariable(ctx, BelongingScopeOwner(2), "FORK_OWNER_VAR", "owner", "")
	require.NoError(t, err)
	_, err = InsertVariable(ctx, BelongingScopeRepo(2), "FORK_REPO_VAR", "repo", "")
	require.NoError(t, err)
	for _, tt := range []struct {
		name                                 string
		private, fork, disabled, sendSecrets bool
		event                                string
		wantDisabled, wantVariables          bool
	}{
		{"private defaults", true, true, false, false, "pull_request", false, false},
		{"private opt-in", true, true, false, true, "pull_request", false, true},
		{"private disabled", true, true, true, false, "pull_request", true, false},
		{"public unchanged", false, true, true, true, "pull_request", false, true},
		{"same repository", true, false, true, false, "pull_request", false, true},
		{"trusted target", true, true, true, false, "pull_request_target", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &repo_model.ActionsConfig{OverrideForkPullRequestConfig: true, ForkPullRequestConfig: repo_model.ForkPullRequestConfig{DisableForkPullRequestWorkflows: tt.disabled, SendSecretsToForkPullRequests: tt.sendSecrets}}
			repo := &repo_model.Repository{ID: 2, OwnerID: 2, IsPrivate: tt.private, Units: []*repo_model.RepoUnit{{Type: unit.TypeActions, Config: cfg}}}
			run := &ActionRun{RepoID: repo.ID, Repo: repo, IsForkPullRequest: tt.fork, TriggerEvent: tt.event}
			disabled, err := run.IsForkPullRequestWorkflowDisabled(ctx)
			require.NoError(t, err)
			assert.Equal(t, tt.wantDisabled, disabled)
			variables, err := GetVariablesOfRun(ctx, run)
			require.NoError(t, err)
			if tt.wantVariables {
				assert.Equal(t, "global", variables["FORK_GLOBAL_VAR"])
				assert.Equal(t, "owner", variables["FORK_OWNER_VAR"])
				assert.Equal(t, "repo", variables["FORK_REPO_VAR"])
			} else {
				assert.Empty(t, variables)
			}
		})
	}
}

func TestForkPullRequestTokenPermissions(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	for _, tt := range []struct {
		name                                             string
		private, fork, sendWrite, crossRepo, restrictMax bool
		want                                             perm.AccessMode
	}{
		{"private default", true, true, false, false, false, perm.AccessModeRead},
		{"private opt-in", true, true, true, false, false, perm.AccessModeWrite},
		{"public ignores opt-in", false, true, true, false, false, perm.AccessModeRead},
		{"cross repository stays read-only", true, true, true, true, false, perm.AccessModeRead},
		{"maximum still applies", true, true, true, false, true, perm.AccessModeRead},
		{"same repository unchanged", true, false, false, false, false, perm.AccessModeWrite},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &repo_model.ActionsConfig{OverrideOwnerConfig: true, TokenPermissionMode: repo_model.ActionsTokenPermissionModePermissive, OverrideForkPullRequestConfig: true, ForkPullRequestConfig: repo_model.ForkPullRequestConfig{SendWriteTokensToForkPullRequests: tt.sendWrite}}
			if tt.restrictMax {
				maxPerms := repo_model.MakeRestrictedPermissions()
				cfg.MaxTokenPermissions = &maxPerms
			}
			repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
			repo.IsPrivate = tt.private
			repo.Units = []*repo_model.RepoUnit{{Type: unit.TypeActions, Config: cfg}}
			run := &ActionRun{IsForkPullRequest: tt.fork, TriggerEvent: "pull_request"}
			task := &ActionTask{IsForkPullRequest: tt.fork, Job: &ActionRunJob{RepoID: repo.ID, Repo: repo, Run: run}}
			target := repo
			if tt.crossRepo {
				target = &repo_model.Repository{ID: 4}
			}
			perms, err := ComputeTaskTokenPermissions(ctx, task, target)
			require.NoError(t, err)
			assert.Equal(t, tt.want, perms.UnitAccessModes[unit.TypeCode])
			if tt.private && tt.fork && tt.sendWrite && !tt.crossRepo {
				run.TriggerEvent = "pull_request_target"
				perms, err = ComputeTaskTokenPermissions(ctx, task, target)
				require.NoError(t, err)
				assert.Equal(t, perm.AccessModeRead, perms.UnitAccessModes[unit.TypeCode])
			}
		})
	}
}

func TestForkPullRequestConfigInheritance(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	ownerCfg := OwnerActionsConfig{ForkPullRequests: repo_model.ForkPullRequestConfig{
		DisableForkPullRequestWorkflows:   true,
		SendWriteTokensToForkPullRequests: true,
		SendSecretsToForkPullRequests:     true,
		SkipForkPullRequestApproval:       true,
	}}
	require.NoError(t, SetOwnerActionsConfig(ctx, 2, ownerCfg))
	cfg := &repo_model.ActionsConfig{OverrideOwnerConfig: true, TokenPermissionMode: repo_model.ActionsTokenPermissionModePermissive}
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 2})
	repo.Units = []*repo_model.RepoUnit{{Type: unit.TypeActions, Config: cfg}}
	run := &ActionRun{RepoID: repo.ID, Repo: repo, IsForkPullRequest: true, TriggerEvent: "pull_request"}
	task := &ActionTask{IsForkPullRequest: true, Job: &ActionRunJob{RepoID: repo.ID, Repo: repo, Run: run}}
	assertPolicy := func(want repo_model.ForkPullRequestConfig, wantToken perm.AccessMode) {
		t.Helper()
		got, err := GetEffectiveForkPullRequestConfig(ctx, repo)
		require.NoError(t, err)
		assert.Equal(t, want, got)
		disabled, err := run.IsForkPullRequestWorkflowDisabled(ctx)
		require.NoError(t, err)
		assert.Equal(t, want.DisableForkPullRequestWorkflows, disabled)
		secretsAllowed, err := run.CanAccessSecrets(ctx)
		require.NoError(t, err)
		assert.Equal(t, want.SendSecretsToForkPullRequests, secretsAllowed)
		perms, err := ComputeTaskTokenPermissions(ctx, task, repo)
		require.NoError(t, err)
		assert.Equal(t, wantToken, perms.UnitAccessModes[unit.TypeCode])
	}
	assertPolicy(ownerCfg.ForkPullRequests, perm.AccessModeWrite)
	cfg.OverrideForkPullRequestConfig = true
	assertPolicy(repo_model.ForkPullRequestConfig{}, perm.AccessModeRead)
	ownerCfg.ForkPullRequests.SendSecretsToForkPullRequests = false
	require.NoError(t, SetOwnerActionsConfig(ctx, 2, ownerCfg))
	assertPolicy(repo_model.ForkPullRequestConfig{}, perm.AccessModeRead)
	cfg.OverrideForkPullRequestConfig = false
	assertPolicy(ownerCfg.ForkPullRequests, perm.AccessModeWrite)

	repo = unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	repo.Units = []*repo_model.RepoUnit{{Type: unit.TypeActions, Config: cfg}}
	run.Repo, run.RepoID = repo, repo.ID
	task.Job.Repo, task.Job.RepoID = repo, repo.ID
	cfg.OverrideForkPullRequestConfig = true
	cfg.ForkPullRequestConfig = repo_model.ForkPullRequestConfig{
		SendWriteTokensToForkPullRequests: true,
		SendSecretsToForkPullRequests:     true,
		SkipForkPullRequestApproval:       true,
	}
	ownerCfg.ForkPullRequests = cfg.ForkPullRequestConfig
	require.NoError(t, SetOwnerActionsConfig(ctx, repo.OwnerID, ownerCfg))
	assertPolicy(cfg.ForkPullRequestConfig, perm.AccessModeWrite)
	ownerCfg.ForkPullRequests = repo_model.ForkPullRequestConfig{DisableForkPullRequestWorkflows: true}
	require.NoError(t, SetOwnerActionsConfig(ctx, repo.OwnerID, ownerCfg))
	assertPolicy(ownerCfg.ForkPullRequests, perm.AccessModeRead)
}
