// Copyright 2015 The Gogs Authors. All rights reserved.
// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package wiki

import (
	"context"
	"fmt"
	"path"
	"strings"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	system_model "gitea.dev/models/system"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/globallock"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/util"
	asymkey_service "gitea.dev/services/asymkey"
	"gitea.dev/services/audit"
	repo_service "gitea.dev/services/repository"
)

func getWikiWorkingLockKey(repoID int64) string {
	return fmt.Sprintf("wiki_working_%d", repoID)
}

// InitWiki initializes a wiki for repository,
// it does nothing when repository already has wiki.
func InitWiki(ctx context.Context, repo *repo_model.Repository) error {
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

// prepareGitPath try to find a suitable file path with file name by the given raw wiki name.
// A nil commit means the branch doesn't exist yet.
// return: existence, prepared file path with name, error
func prepareGitPath(ctx context.Context, gitRepo *git.Repository, commit *git.Commit, wikiPath WebPath) (bool, string, error) {
	gitPath := WebPathToGitPath(wikiPath)
	if commit == nil {
		return false, gitPath, nil
	}
	entries, err := ListFiles(ctx, gitRepo, commit)
	if err != nil {
		return false, "", err
	}
	matches := FindEntries(entries, wikiPath)
	if len(matches) > 0 {
		return true, matches[0].Name(), nil
	}
	return false, gitPath, nil
}

func checkWikiPathConflict(ctx context.Context, gitRepo *git.Repository, tree *git.Tree, filename string, isNew bool) error {
	prefix := ""
	for part := range strings.SplitSeq(filename, "/") {
		prefix = path.Join(prefix, part)
		entry, err := tree.GetTreeEntryByPath(ctx, gitRepo, prefix)
		if git.IsErrNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		isParent := prefix != filename
		if entry.IsDir() != isParent || (isNew && !isParent) {
			return repo_model.ErrWikiAlreadyExist{Title: prefix}
		}
	}
	return nil
}

// updateWikiPage adds a new page or edits an existing page in repository wiki.
func updateWikiPage(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, oldFilename string, newWikiName WebPath, content, message string, isNew bool) (err error) {
	err = repo.MustNotBeArchived()
	if err != nil {
		return err
	}

	if err = validateWebPath(newWikiName); err != nil {
		return err
	}
	releaser, err := globallock.Lock(ctx, getWikiWorkingLockKey(repo.ID))
	if err != nil {
		return err
	}
	defer releaser()

	if err = InitWiki(ctx, repo); err != nil {
		return fmt.Errorf("InitWiki: %w", err)
	}

	hasDefaultBranch := git.IsBranchExist(ctx, repo.WikiStorageRepo(), repo.DefaultWikiBranch)

	basePath, _, cleanup, err := repo_module.CreateTemporaryGitRepo("update-wiki")
	if err != nil {
		return err
	}
	defer cleanup()

	cloneOpts := git.CloneRepoOptions{
		Bare:   true,
		Shared: true,
	}

	if hasDefaultBranch {
		cloneOpts.Branch = repo.DefaultWikiBranch
	}

	if err := git.CloneRepoToLocal(ctx, repo.WikiStorageRepo(), basePath, cloneOpts); err != nil {
		log.Error("Failed to clone repository: %s (%v)", repo.FullName(), err)
		return fmt.Errorf("failed to clone repository: %s (%w)", repo.FullName(), err)
	}

	gitRepo, err := git.OpenRepositoryLocal(ctx, basePath)
	if err != nil {
		log.Error("Unable to open temporary repository: %s (%v)", basePath, err)
		return fmt.Errorf("failed to open new temporary repository in: %s %w", basePath, err)
	}
	defer gitRepo.Close()

	newWikiPath := PageGitPath(newWikiName, oldFilename)
	var headTree *git.Tree
	if hasDefaultBranch {
		head, err := gitRepo.GetBranchCommit(ctx, cloneOpts.Branch)
		if err != nil {
			return err
		}
		headTree = head.Tree()
		if err := checkWikiPathConflict(ctx, gitRepo, headTree, newWikiPath, isNew); err != nil {
			return err
		}
		if err := gitRepo.ReadTreeToIndex(ctx, "HEAD"); err != nil {
			log.Error("Unable to read HEAD tree to index in: %s %v", basePath, err)
			return fmt.Errorf("unable to read HEAD tree to index in: %s %w", basePath, err)
		}
	}

	useCRLF := false
	if !isNew {
		if markup.DetectRendererTypeByFilename(oldFilename) == nil {
			return repo_model.ErrWikiInvalidFileName{FileName: oldFilename}
		}
		files, err := gitRepo.LsTree(ctx, cloneOpts.Branch, oldFilename)
		if err != nil {
			return err
		}
		for _, filename := range files {
			if filename == oldFilename {
				blob, err := headTree.GetBlobByPath(ctx, gitRepo, oldFilename)
				if err != nil {
					return err
				}
				sample, err := blob.GetBlobContent(ctx, 4096)
				if err != nil {
					return err
				}
				useCRLF = strings.Contains(sample, "\r\n")

				if err := gitRepo.RemoveFilesFromIndex(ctx, oldFilename); err != nil {
					return err
				}
			}
		}
	}
	// FIXME: The wiki doesn't have lfs support at present - if this changes need to check attributes here

	content = util.NormalizeStringEOL(content)
	if useCRLF {
		content = strings.ReplaceAll(content, "\n", "\r\n")
	}
	objectHash, err := gitRepo.HashObjectBytes(ctx, []byte(content))
	if err != nil {
		log.Error("HashObject failed: %v", err)
		return err
	}

	if err := gitRepo.AddObjectToIndex(ctx, "100644", objectHash, newWikiPath); err != nil {
		log.Error("AddObjectToIndex failed: %v", err)
		return err
	}

	tree, err := gitRepo.WriteTree(ctx)
	if err != nil {
		log.Error("WriteTree failed: %v", err)
		return err
	}

	commitTreeOpts := git.CommitTreeOpts{
		Message: message,
	}

	committer := doer.NewGitSig()

	originalGitRepo, closer, err := git.RepositoryFromContextOrOpen(ctx, repo.WikiStorageRepo())
	if err != nil {
		return fmt.Errorf("unable to open wiki repository: %w", err)
	}
	defer closer.Close()

	sign, signingKey, signer, _ := asymkey_service.SignWikiCommit(ctx, repo, originalGitRepo, doer)
	if sign {
		commitTreeOpts.Key = signingKey
		if repo.GetTrustModel() == repo_model.CommitterTrustModel || repo.GetTrustModel() == repo_model.CollaboratorCommitterTrustModel {
			committer = signer
		}
	} else {
		commitTreeOpts.NoGPGSign = true
	}
	if hasDefaultBranch {
		commitTreeOpts.Parents = []string{"HEAD"}
	}

	commitHash, err := git.CommitTree(ctx, gitRepo, doer.NewGitSig(), committer, tree.ID.String(), commitTreeOpts)
	if err != nil {
		log.Error("CommitTree failed: %v", err)
		return err
	}

	if err := git.PushFromLocal(ctx, basePath, repo.WikiStorageRepo(), git.PushOptions{
		Branch: fmt.Sprintf("%s:%s%s", commitHash.String(), git.BranchPrefix, repo.DefaultWikiBranch),
		Env: repo_module.FullPushingEnvironment(
			doer,
			doer,
			repo,
			repo.Name+".wiki",
			0,
			0,
		),
	}); err != nil {
		log.Error("Push failed: %v", err)
		if git.IsErrPushOutOfDate(err) || git.IsErrPushRejected(err) {
			return err
		}
		return fmt.Errorf("failed to push: %w", err)
	}

	return nil
}

// AddWikiPage adds a new wiki page with a given wikiPath.
func AddWikiPage(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, wikiName WebPath, content, message string) error {
	return updateWikiPage(ctx, doer, repo, "", wikiName, content, message, true)
}

// EditWikiPage replaces the original file using the current filename rules.
func EditWikiPage(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, oldFilename string, newWikiName WebPath, content, message string) error {
	return updateWikiPage(ctx, doer, repo, oldFilename, newWikiName, content, message, false)
}

// DeleteWikiPage deletes a wiki page identified by its path.
func DeleteWikiPage(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, wikiName WebPath) (err error) {
	err = repo.MustNotBeArchived()
	if err != nil {
		return err
	}

	releaser, err := globallock.Lock(ctx, getWikiWorkingLockKey(repo.ID))
	if err != nil {
		return err
	}
	defer releaser()

	if err = InitWiki(ctx, repo); err != nil {
		return fmt.Errorf("InitWiki: %w", err)
	}

	basePath, _, cleanup, err := repo_module.CreateTemporaryGitRepo("update-wiki")
	if err != nil {
		return err
	}
	defer cleanup()

	if err := git.CloneRepoToLocal(ctx, repo.WikiStorageRepo(), basePath, git.CloneRepoOptions{
		Bare:   true,
		Shared: true,
		Branch: repo.DefaultWikiBranch,
	}); err != nil {
		log.Error("Failed to clone repository: %s (%v)", repo.FullName(), err)
		return fmt.Errorf("failed to clone repository: %s (%w)", repo.FullName(), err)
	}

	gitRepo, err := git.OpenRepositoryLocal(ctx, basePath)
	if err != nil {
		log.Error("Unable to open temporary repository: %s (%v)", basePath, err)
		return fmt.Errorf("failed to open new temporary repository in: %s %w", basePath, err)
	}
	defer gitRepo.Close()

	if err := gitRepo.ReadTreeToIndex(ctx, "HEAD"); err != nil {
		log.Error("Unable to read HEAD tree to index in: %s %v", basePath, err)
		return fmt.Errorf("unable to read HEAD tree to index in: %s %w", basePath, err)
	}

	head, err := gitRepo.GetBranchCommit(ctx, repo.DefaultWikiBranch)
	if err != nil {
		return err
	}
	found, wikiPath, err := prepareGitPath(ctx, gitRepo, head, wikiName)
	if err != nil {
		return err
	}
	if found {
		err := gitRepo.RemoveFilesFromIndex(ctx, wikiPath)
		if err != nil {
			return err
		}
	} else {
		return util.ErrNotExist
	}

	// FIXME: The wiki doesn't have lfs support at present - if this changes need to check attributes here

	tree, err := gitRepo.WriteTree(ctx)
	if err != nil {
		return err
	}
	message := fmt.Sprintf("Delete page %q", wikiName)
	commitTreeOpts := git.CommitTreeOpts{
		Message: message,
		Parents: []string{"HEAD"},
	}

	committer := doer.NewGitSig()

	originalGitRepo, closer, err := git.RepositoryFromContextOrOpen(ctx, repo.WikiStorageRepo())
	if err != nil {
		return fmt.Errorf("unable to open wiki repository: %w", err)
	}
	defer closer.Close()

	sign, signingKey, signer, _ := asymkey_service.SignWikiCommit(ctx, repo, originalGitRepo, doer)
	if sign {
		commitTreeOpts.Key = signingKey
		if repo.GetTrustModel() == repo_model.CommitterTrustModel || repo.GetTrustModel() == repo_model.CollaboratorCommitterTrustModel {
			committer = signer
		}
	} else {
		commitTreeOpts.NoGPGSign = true
	}

	commitHash, err := git.CommitTree(ctx, gitRepo, doer.NewGitSig(), committer, tree.ID.String(), commitTreeOpts)
	if err != nil {
		return err
	}

	if err := git.PushFromLocal(ctx, basePath, repo.WikiStorageRepo(), git.PushOptions{
		Branch: fmt.Sprintf("%s:%s%s", commitHash.String(), git.BranchPrefix, repo.DefaultWikiBranch),
		Env: repo_module.FullPushingEnvironment(
			doer,
			doer,
			repo,
			repo.Name+".wiki",
			0,
			0,
		),
	}); err != nil {
		if git.IsErrPushOutOfDate(err) || git.IsErrPushRejected(err) {
			return err
		}
		return fmt.Errorf("Push: %w", err)
	}

	return nil
}

// DeleteWiki removes the actual and local copy of repository wiki.
func DeleteWiki(ctx context.Context, repo *repo_model.Repository) error {
	if err := repo_service.UpdateRepositoryUnits(ctx, repo, nil, []unit.Type{unit.TypeWiki}); err != nil {
		return err
	}

	if err := git.DeleteRepository(ctx, repo.WikiStorageRepo()); err != nil {
		desc := fmt.Sprintf("Delete wiki repository files (%s): %v", repo.FullName(), err)
		// Note we use the db.DefaultContext here rather than passing in a context as the context may be cancelled
		if err = system_model.CreateNotice(graceful.GetManager().ShutdownContext(), system_model.NoticeRepository, desc); err != nil {
			log.Error("CreateRepositoryNotice: %v", err)
		}
	}

	audit.Record(ctx, audit_model.RepositoryWikiDelete, repo)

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
