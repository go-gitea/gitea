// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"slices"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	issue_indexer "gitea.dev/modules/indexer/issues"
	"gitea.dev/modules/log"
	"gitea.dev/modules/util"
	actions_service "gitea.dev/services/actions"
	"gitea.dev/services/audit"
)

// UpdateRepositoryUnits updates a repository's units
func UpdateRepositoryUnits(ctx context.Context, repo *repo_model.Repository, units []repo_model.RepoUnit, deleteUnitTypes []unit.Type) (err error) {
	disableActions := slices.Contains(deleteUnitTypes, unit.TypeActions)

	err = db.WithTx(ctx, func(ctx context.Context) error {
		units = slices.DeleteFunc(units, func(u repo_model.RepoUnit) bool { return u.Config == nil && repo.UnitEnabled(ctx, u.Type) }) // keep their stored config

		// Delete existing settings of units before adding again
		for _, u := range units {
			deleteUnitTypes = append(deleteUnitTypes, u.Type)
		}

		for _, u := range units {
			if u.Type == unit.TypeActions {
				if err := actions_service.DetectAndHandleSchedules(ctx, repo); err != nil {
					log.Error("DetectAndHandleSchedules: %v", err)
				}
				break
			}
		}

		if _, err = db.GetEngine(ctx).Where("repo_id = ?", repo.ID).In("type", deleteUnitTypes).Delete(new(repo_model.RepoUnit)); err != nil {
			return err
		}

		if len(units) > 0 {
			if err = db.Insert(ctx, units); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return err
	}
	repo.Units = nil

	// only disabling stops in-progress schedule runs
	if disableActions {
		if err := actions_service.CleanRepoScheduleTasks(ctx, repo); err != nil {
			log.Error("CleanRepoScheduleTasks: %v", err)
		}
	}
	return nil
}

// SetRepositoryArchived archives or unarchives a repository
func SetRepositoryArchived(ctx context.Context, repo *repo_model.Repository, archived bool) error {
	if err := repo_model.SetArchiveRepoState(ctx, repo, archived); err != nil {
		log.Error("Failed to %s repository %s: %v", util.Iif(archived, "archive", "unarchive"), repo.FullName(), err)
		return err
	}

	if archived {
		AfterRepoArchived(ctx, repo)
		return nil
	}

	if repo.UnitEnabled(ctx, unit.TypeActions) {
		if err := actions_service.DetectAndHandleSchedules(ctx, repo); err != nil {
			log.Error("DetectAndHandleSchedules for un-archived repo %s: %v", repo.FullName(), err)
		}
	}
	audit.Record(ctx, audit_model.RepositoryUnarchive, repo)
	log.Trace("Repository was un-archived: %s", repo.FullName())
	issue_indexer.UpdateRepoIndexer(ctx, repo.ID)
	return nil
}

func AfterRepoArchived(ctx context.Context, repo *repo_model.Repository) {
	if err := actions_service.CleanRepoScheduleTasks(ctx, repo); err != nil {
		log.Error("CleanRepoScheduleTasks for archived repo %s: %v", repo.FullName(), err)
	}
	audit.Record(ctx, audit_model.RepositoryArchive, repo)
	log.Trace("Repository was archived: %s", repo.FullName())
	issue_indexer.UpdateRepoIndexer(ctx, repo.ID)
}
