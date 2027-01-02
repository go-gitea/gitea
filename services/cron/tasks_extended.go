// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package cron

import (
	"context"
	"time"

	activities_model "gitea.dev/models/activities"
	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/system"
	user_model "gitea.dev/models/user"
	issue_indexer "gitea.dev/modules/indexer/issues"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/updatechecker"
	asymkey_service "gitea.dev/services/asymkey"
	"gitea.dev/services/audit"
	repo_service "gitea.dev/services/repository"
	user_service "gitea.dev/services/user"
)

func registerDeleteInactiveUsers() {
	RegisterTaskFatal("delete_inactive_accounts", &OlderThanConfig{OlderThan: time.Minute * time.Duration(setting.Service.ActiveCodeLives)}, func(ctx context.Context, doer *user_model.User, config *OlderThanConfig) error {
		return user_service.DeleteInactiveUsers(audit.WithDoer(ctx, doer), config.OlderThan)
	})
}

func registerRewriteAllPublicKeys() {
	RegisterTaskFatal("resync_all_sshkeys", &BaseConfig{}, func(ctx context.Context, _ *user_model.User, _ *BaseConfig) error {
		return asymkey_service.RewriteAllPublicKeys(ctx)
	})
}

func registerRewriteAllPrincipalKeys() {
	RegisterTaskFatal("resync_all_sshprincipals", &BaseConfig{}, func(ctx context.Context, _ *user_model.User, _ *BaseConfig) error {
		return asymkey_service.RewriteAllPrincipalKeys(ctx)
	})
}

func registerRepositoryUpdateHook() {
	RegisterTaskFatal("resync_all_hooks", &BaseConfig{}, func(ctx context.Context, _ *user_model.User, _ *BaseConfig) error {
		return repo_service.SyncRepositoryHooks(ctx)
	})
}

func registerReinitMissingRepositories() {
	RegisterTaskFatal("reinit_missing_repos", &BaseConfig{}, func(ctx context.Context, _ *user_model.User, _ *BaseConfig) error {
		return repo_service.ReinitMissingRepositories(ctx)
	})
}

func registerDeleteMissingRepositories() {
	RegisterTaskFatal("delete_missing_repos", &BaseConfig{}, func(ctx context.Context, user *user_model.User, _ *BaseConfig) error {
		return repo_service.DeleteMissingRepositories(ctx, user)
	})
}

func registerRemoveRandomAvatars() {
	RegisterTaskFatal("delete_generated_repository_avatars", &BaseConfig{}, func(ctx context.Context, _ *user_model.User, _ *BaseConfig) error {
		return repo_service.RemoveRandomAvatars(ctx)
	})
}

func registerDeleteOldActions() {
	RegisterTaskFatal("delete_old_actions", &OlderThanConfig{}, func(ctx context.Context, _ *user_model.User, config *OlderThanConfig) error {
		return activities_model.DeleteOldActions(ctx, config.OlderThan)
	})
}

func registerDeleteOldAuditEvents() {
	if !setting.AuditRecordEnabled() || setting.AuditRetentionPeriod() <= 0 {
		return
	}

	RegisterTaskFatal("delete_old_audit_events", &OlderThanConfig{OlderThan: setting.AuditRetentionPeriod()}, func(ctx context.Context, _ *user_model.User, config *OlderThanConfig) error {
		return audit_model.DeleteOldEvents(ctx, config.OlderThan)
	})
}

func registerUpdateGiteaChecker() {
	type UpdateCheckerConfig struct {
		BaseConfig
		HTTPEndpoint string `ini:"HTTP_ENDPOINT"`
	}
	RegisterTaskFatal("update_checker", &UpdateCheckerConfig{}, func(ctx context.Context, _ *user_model.User, config *UpdateCheckerConfig) error {
		return updatechecker.GiteaUpdateChecker(config.HTTPEndpoint)
	})
}

func registerDeleteOldSystemNotices() {
	RegisterTaskFatal("delete_old_system_notices", &OlderThanConfig{}, func(ctx context.Context, _ *user_model.User, config *OlderThanConfig) error {
		return system.DeleteOldSystemNotices(ctx, config.OlderThan)
	})
}

type GCLFSConfig struct {
	BaseConfig

	OlderThan time.Duration

	LastUpdatedMoreThanAgo time.Duration

	NumberToCheckPerRepo int64

	ProportionToCheckPerRepo float64
}

func registerGCLFS() {
	if !setting.LFS.StartServer {
		return
	}

	RegisterTaskFatal("gc_lfs", &GCLFSConfig{}, func(ctx context.Context, _ *user_model.User, config *GCLFSConfig) error {
		return repo_service.GarbageCollectLFSMetaObjects(ctx, repo_service.GarbageCollectLFSMetaObjectsOptions{
			AutoFix:                 true,
			OlderThan:               time.Now().Add(-config.OlderThan),
			UpdatedLessRecentlyThan: time.Now().Add(-config.LastUpdatedMoreThanAgo),
		})
	})
}

func registerRebuildIssueIndexer() {
	RegisterTaskFatal("rebuild_issue_indexer", &BaseConfig{}, func(ctx context.Context, _ *user_model.User, _ *BaseConfig) error {
		return issue_indexer.PopulateIssueIndexer(ctx)
	})
}

func initExtendedTasks() {
	registerDeleteInactiveUsers()
	registerRewriteAllPublicKeys()
	registerRewriteAllPrincipalKeys()
	registerRepositoryUpdateHook()
	registerReinitMissingRepositories()
	registerDeleteMissingRepositories()
	registerRemoveRandomAvatars()
	registerDeleteOldActions()
	registerDeleteOldAuditEvents()
	registerUpdateGiteaChecker()
	registerDeleteOldSystemNotices()
	registerGCLFS()
	registerRebuildIssueIndexer()
}
