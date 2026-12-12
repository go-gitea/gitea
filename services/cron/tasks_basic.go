// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cron

import (
	"context"
	"time"

	git_model "gitea.dev/models/git"
	"gitea.dev/models/repostats"
	user_model "gitea.dev/models/user"
	"gitea.dev/models/webhook"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/setting"
	"gitea.dev/services/auth"
	"gitea.dev/services/mergequeue"
	"gitea.dev/services/migrations"
	mirror_service "gitea.dev/services/mirror"
	packages_cleanup_service "gitea.dev/services/packages/cleanup"
	repo_service "gitea.dev/services/repository"
)

func initBasicTasks() {
	if setting.Mirror.Enabled {
		type UpdateMirrorTaskConfig struct {
			BaseConfig
			PullLimit int
			PushLimit int
		}
		RegisterTaskFatal("update_mirrors", &UpdateMirrorTaskConfig{
			BaseConfig: BaseConfig{
				Enabled:    true,
				RunAtStart: false,
				Schedule:   "@every 10m",
			},
			PullLimit: 50,
			PushLimit: 50,
		}, func(ctx context.Context, _ *user_model.User, cfg *UpdateMirrorTaskConfig) error {
			return mirror_service.Update(ctx, cfg.PullLimit, cfg.PushLimit)
		})
	}

	type RepoHealthCheckConfig struct {
		BaseConfig
		Timeout time.Duration
		Args    []string `delim:" "`
	}
	RegisterTaskFatal("repo_health_check", &RepoHealthCheckConfig{
		BaseConfig: BaseConfig{
			Enabled:    true,
			RunAtStart: false,
			Schedule:   "@midnight",
		},
		Timeout: time.Duration(setting.Git.Timeout.GC) * time.Second,
		Args:    []string{},
	}, func(ctx context.Context, _ *user_model.User, config *RepoHealthCheckConfig) error {
		// the git args are set by config, they can be safe to be trusted
		return repo_service.GitFsckRepos(ctx, config.Timeout, gitcmd.ToTrustedCmdArgs(config.Args))
	})

	RegisterTaskFatal("check_repo_stats", &BaseConfig{
		Enabled:    true,
		RunAtStart: true,
		Schedule:   "@midnight",
	}, func(ctx context.Context, _ *user_model.User, _ *BaseConfig) error {
		return repostats.CheckRepoStats(ctx)
	})

	RegisterTaskFatal("sync_external_users", &UpdateExistingConfig{
		BaseConfig: BaseConfig{
			Enabled:    true,
			RunAtStart: false,
			Schedule:   "@midnight",
		},
		UpdateExisting: true,
	}, func(ctx context.Context, _ *user_model.User, config *UpdateExistingConfig) error {
		return auth.SyncExternalUsers(ctx, config.UpdateExisting)
	})

	RegisterTaskFatal("deleted_branches_cleanup", &OlderThanConfig{
		BaseConfig: BaseConfig{
			Enabled:    true,
			RunAtStart: true,
			Schedule:   "@midnight",
		},
		OlderThan: 24 * time.Hour,
	}, func(ctx context.Context, _ *user_model.User, config *OlderThanConfig) error {
		git_model.RemoveOldDeletedBranches(ctx, config.OlderThan)
		return nil
	})

	if !setting.Repository.DisableMigrations {
		RegisterTaskFatal("update_migration_poster_id", &BaseConfig{
			Enabled:    true,
			RunAtStart: true,
			Schedule:   "@midnight",
		}, func(ctx context.Context, _ *user_model.User, _ *BaseConfig) error {
			return migrations.UpdateMigrationPosterID(ctx)
		})
	}

	RegisterTaskFatal("cleanup_hook_task_table", &CleanupHookTaskConfig{
		BaseConfig: BaseConfig{
			Enabled:    true,
			RunAtStart: false,
			Schedule:   "@midnight",
		},
		CleanupType:  "OlderThan",
		OlderThan:    168 * time.Hour,
		NumberToKeep: 10,
	}, func(ctx context.Context, _ *user_model.User, config *CleanupHookTaskConfig) error {
		return webhook.CleanupHookTaskTable(ctx, webhook.ToHookTaskCleanupType(config.CleanupType), config.OlderThan, config.NumberToKeep)
	})

	if setting.Packages.Enabled {
		RegisterTaskFatal("cleanup_packages", &OlderThanConfig{
			BaseConfig: BaseConfig{
				Enabled:    true,
				RunAtStart: true,
				Schedule:   "@midnight",
			},
			OlderThan: 24 * time.Hour,
		}, func(ctx context.Context, _ *user_model.User, config *OlderThanConfig) error {
			return packages_cleanup_service.CleanupTask(ctx, config.OlderThan)
		})
	}

	RegisterTaskFatal("sync_repo_licenses", &BaseConfig{
		Enabled:    false,
		RunAtStart: false,
		Schedule:   "@annually",
	}, func(ctx context.Context, _ *user_model.User, _ *BaseConfig) error {
		return repo_service.SyncRepoLicenses(ctx)
	})

	RegisterTaskFatal("check_merge_queues", &BaseConfig{
		Enabled: true, Schedule: "@every 1m",
	}, func(ctx context.Context, _user *user_model.User, _cfg *BaseConfig) error {
		return mergequeue.CheckAllQueues(ctx)
	})
}
