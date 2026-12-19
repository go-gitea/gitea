// Copyright 2015 The Gogs Authors. All rights reserved.
// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package wiki

import (
	"context"
	"fmt"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/git"
	"gitea.dev/modules/globallock"
	repo_service "gitea.dev/services/repository"
)

type EntryMeta struct {
	IsDir  bool
	IsPage bool

	WebTitle string // e.g.: "Discuss N/A"
	WebLink  string // e.g.: "parent-dir/Discuss-N%2FA"
	GitDir   string // e.g.: "parent dir"
	GitPath  string // e.g.: "parent dir/Discuss N%2FA.md"
	GitEntry *git.TreeEntry

	LastCommit *git.Commit
}

func withWikiWorkingLockKey(ctx context.Context, repoID int64, fn func(ctx context.Context) error) error {
	lockKey := fmt.Sprintf("wiki_working_%d", repoID)
	return globallock.LockAndDo(ctx, lockKey, fn)
}

// InitWiki initializes a wiki for repository,
// it does nothing when repository already has wiki.
func InitWiki(ctx context.Context, repo *repo_model.Repository) error {
	return withWikiWorkingLockKey(ctx, repo.ID, func(ctx context.Context) error {
		return initWiki(ctx, repo)
	})
}

func initWiki(ctx context.Context, repo *repo_model.Repository) error {
	// don't use HasWiki because the error should not be ignored.
	if exist, err := git.IsRepositoryExist(ctx, repo.WikiStorageRepo()); err != nil {
		return err
	} else if exist {
		return nil
	}

	// wiki's object format should be the same as repository's
	if err := git.InitRepository(ctx, repo.WikiStorageRepo(), repo.ObjectFormatName, repo.DefaultWikiBranch); err != nil {
		return fmt.Errorf("InitRepository: %w", err)
	} else if err = git.CreateDelegateHooks(ctx, repo.WikiStorageRepo()); err != nil {
		return fmt.Errorf("createDelegateHooks: %w", err)
	}
	return nil
}

func ChangeDefaultWikiBranch(ctx context.Context, repo *repo_model.Repository, newBranch string) error {
	if !git.IsValidRefPattern(newBranch) {
		return fmt.Errorf("invalid branch name: %s", newBranch)
	}
	return db.WithTx(ctx, func(ctx context.Context) error {
		repo.DefaultWikiBranch = newBranch
		if err := repo_model.UpdateRepositoryColsNoAutoTime(ctx, repo, "default_wiki_branch"); err != nil {
			return fmt.Errorf("unable to update database: %w", err)
		}

		if !repo_service.HasWiki(ctx, repo) {
			return nil
		}

		oldDefBranch, err := git.GetDefaultBranch(ctx, repo.WikiStorageRepo())
		if err != nil {
			return fmt.Errorf("unable to get default branch: %w", err)
		}
		if oldDefBranch == newBranch {
			return nil
		}

		err = git.RenameBranch(ctx, repo.WikiStorageRepo(), oldDefBranch, newBranch)
		if err != nil {
			return fmt.Errorf("unable to rename default branch: %w", err)
		}
		return nil
	})
}
