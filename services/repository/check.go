// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	system_model "gitea.dev/models/system"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/gitcmd"
	"gitea.dev/modules/log"
	"gitea.dev/modules/panicx"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/services/audit"

	"golang.org/x/sync/errgroup"
	"xorm.io/builder"
)

// GitFsckRepos calls 'git fsck' to check repository health.
func GitFsckRepos(ctx context.Context, timeout time.Duration, args gitcmd.TrustedCmdArgs) error {
	log.Trace("Doing: GitFsck")

	if err := db.Iterate(
		ctx,
		builder.Expr("id>0 AND is_fsck_enabled=?", true),
		func(ctx context.Context, repo *repo_model.Repository) error {
			select {
			case <-ctx.Done():
				return db.ErrCancelledf("before fsck of %s", repo.FullName())
			default:
			}
			return GitFsckRepo(ctx, repo, timeout, args)
		},
	); err != nil {
		log.Trace("Error: GitFsck: %v", err)
		return err
	}

	log.Trace("Finished: GitFsck")
	return nil
}

// GitFsckRepo calls 'git fsck' to check an individual repository's health.
func GitFsckRepo(ctx context.Context, repo *repo_model.Repository, timeout time.Duration, args gitcmd.TrustedCmdArgs) error {
	log.Trace("Running health check on repository %-v", repo.FullName())
	if err := git.Fsck(ctx, repo, timeout, args); err != nil {
		log.Warn("Failed to health check repository (%-v): %v", repo.FullName(), err)
		if err = system_model.CreateRepositoryNotice("Failed to health check repository (%s): %v", repo.FullName(), err); err != nil {
			log.Error("CreateRepositoryNotice: %v", err)
		}
	}
	return nil
}

// MaintainRepositories maintains each wiki and repository together, forcing a full
// repack when eager is true. It returns iteration or cancellation errors after all work stops.
func MaintainRepositories(ctx context.Context, eager bool, concurrency int) error {
	return forEachRepository(ctx, concurrency, func(ctx context.Context, repo *repo_model.Repository) error {
		return maintainRepository(ctx, repo, eager)
	})
}

// forEachRepository runs visit on at most concurrency repositories at once.
// Wait for all visits before returning an iteration or worker error to the cron task.
func forEachRepository(ctx context.Context, concurrency int, visit func(context.Context, *repo_model.Repository) error) error {
	if concurrency <= 1 {
		return db.Iterate(ctx, nil, visit)
	}

	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(concurrency)
	iterErr := db.Iterate(ctx, nil, func(ctx context.Context, repo *repo_model.Repository) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		group.Go(func() (err error) {
			defer func() {
				if r := recover(); r != nil {
					err = panicx.GuardRecovered(r, "maintaining repository %d", repo.ID)
				}
			}()
			if err := ctx.Err(); err != nil {
				return err
			}
			return visit(ctx, repo)
		})
		return nil
	})
	if err := group.Wait(); err != nil {
		return err
	}
	return iterErr
}

func maintainRepository(ctx context.Context, repo *repo_model.Repository, eager bool) error {
	if ctx.Err() != nil {
		return db.ErrCancelledf("before maintenance of %s", repo.FullName())
	}
	maintainGitRepository(ctx, repo.WikiStorageRepo(), eager)
	if maintainGitRepository(ctx, repo, eager) {
		if err := repo_module.UpdateRepoSize(ctx, repo); err != nil {
			reportMaintenanceFailure("Failed to update the size of %s: %v", repo.LogString(), err)
		}
	}
	return nil
}

func maintainGitRepository(ctx context.Context, gitRepo git.RepositoryFacade, eager bool) (changed bool) {
	if exist, err := git.IsRepositoryExist(ctx, gitRepo); !exist {
		if err != nil {
			log.Error("Failed to check %s: %v", gitRepo.LogString(), err)
		}
		return false
	}
	changed, err := git.MaintainRepository(ctx, gitRepo, eager)
	if ctx.Err() != nil {
		return false
	}
	if err != nil {
		reportMaintenanceFailure("Failed to maintain %s: %v", gitRepo.LogString(), err)
	}
	return changed
}

func reportMaintenanceFailure(format string, args ...any) {
	log.ErrorWithSkip(1, format, args...)
	if err := system_model.CreateRepositoryNotice(format, args...); err != nil {
		log.Error("CreateRepositoryNotice: %v", err)
	}
}

func gatherMissingRepoRecords(ctx context.Context) (repo_model.RepositoryList, error) {
	repos := make([]*repo_model.Repository, 0, 10)
	if err := db.Iterate(
		ctx,
		builder.Gt{"id": 0},
		func(ctx context.Context, repo *repo_model.Repository) error {
			select {
			case <-ctx.Done():
				return db.ErrCancelledf("during gathering missing repo records before checking %s", repo.FullName())
			default:
			}
			exist, err := git.IsRepositoryExist(ctx, repo)
			if err != nil {
				return fmt.Errorf("Unable to check dir for %s. %w", repo.FullName(), err)
			}
			if !exist {
				repos = append(repos, repo)
			}
			return nil
		},
	); err != nil {
		if strings.HasPrefix(err.Error(), "Aborted gathering missing repo") {
			return nil, err
		}
		if err2 := system_model.CreateRepositoryNotice("gatherMissingRepoRecords: %v", err); err2 != nil {
			log.Error("CreateRepositoryNotice: %v", err2)
		}
		return nil, err
	}
	return repos, nil
}

// DeleteMissingRepositories deletes all repository records that lost Git files.
func DeleteMissingRepositories(ctx context.Context, doer *user_model.User) error {
	repos, err := gatherMissingRepoRecords(ctx)
	if err != nil {
		return err
	}

	if len(repos) == 0 {
		return nil
	}

	for _, repo := range repos {
		select {
		case <-ctx.Done():
			return db.ErrCancelledf("during DeleteMissingRepositories before %s", repo.FullName())
		default:
		}
		log.Trace("Deleting %d/%d...", repo.OwnerID, repo.ID)
		if err := DeleteRepositoryDirectly(ctx, repo.ID); err != nil {
			log.Error("Failed to DeleteRepository %-v: Error: %v", repo, err)
			if err2 := system_model.CreateRepositoryNotice("Failed to DeleteRepository (%s) [%d]: Error: %v", repo.FullName(), repo.ID, err); err2 != nil {
				log.Error("CreateRepositoryNotice: %v", err2)
			}
		} else {
			audit.RecordAs(ctx, doer, audit_model.RepositoryDelete, repo)
		}
	}
	return nil
}

// ReinitMissingRepositories reinitializes all repository records that lost Git files.
func ReinitMissingRepositories(ctx context.Context) error {
	repos, err := gatherMissingRepoRecords(ctx)
	if err != nil {
		return err
	}

	if len(repos) == 0 {
		return nil
	}

	for _, repo := range repos {
		select {
		case <-ctx.Done():
			return db.ErrCancelledf("during ReinitMissingRepositories before %s", repo.FullName())
		default:
		}
		log.Trace("Initializing %d/%d...", repo.OwnerID, repo.ID)
		if err := git.InitRepository(ctx, repo, repo.ObjectFormatName, repo.DefaultBranch); err != nil {
			log.Error("Unable (re)initialize repository %d at %s. Error: %v", repo.ID, repo.FullName(), err)
			if err2 := system_model.CreateRepositoryNotice("InitRepository (%s) [%d]: %v", repo.FullName(), repo.ID, err); err2 != nil {
				log.Error("CreateRepositoryNotice: %v", err2)
			}
		}
	}
	return nil
}
