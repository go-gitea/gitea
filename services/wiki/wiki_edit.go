// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package wiki

import (
	"context"
	"fmt"
	"strings"

	audit_model "gitea.dev/models/audit"
	repo_model "gitea.dev/models/repo"
	system_model "gitea.dev/models/system"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/graceful"
	"gitea.dev/modules/log"
	repo_module "gitea.dev/modules/repository"
	"gitea.dev/modules/util"
	asymkey_service "gitea.dev/services/asymkey"
	"gitea.dev/services/audit"
	repo_service "gitea.dev/services/repository"
)

type EditWikiPageOptions struct {
	OldGitPath string // OldGitPath is the old git path of the wiki page: "/foo-bar/page.md"
	NewGitDir  string // NewGitDir is the new git directory of the wiki page: "/new-dir"

	WikiTitle     string
	WikiContent   string
	FileExt       string
	CommitMessage string
}

type wikiTempRepo struct {
	tmpPath          string
	gitRepo          *git.Repository
	hasDefaultBranch bool
	cleanup          []func()
}

func (tmp *wikiTempRepo) Close() error {
	for _, f := range tmp.cleanup {
		f()
	}
	return nil
}

func (tmp *wikiTempRepo) PushCommitToRepo(ctx context.Context, repo *repo_model.Repository, doer *user_model.User, message string) error {
	tree, err := tmp.gitRepo.WriteTree(ctx)
	if err != nil {
		return fmt.Errorf("WriteTree: %w", err)
	}

	commitTreeOpts := git.CommitTreeOpts{Message: message}

	committer := doer.NewGitSig()

	originalGitRepo, err := git.OpenRepositoryFromContext(ctx, repo.WikiStorageRepo())
	if err != nil {
		return fmt.Errorf("unable to open wiki repository: %w", err)
	}
	defer originalGitRepo.Close()

	sign, signingKey, signer, _ := asymkey_service.SignWikiCommit(ctx, repo, originalGitRepo, doer)
	if sign {
		commitTreeOpts.Key = signingKey
		if repo.GetTrustModel() == repo_model.CommitterTrustModel || repo.GetTrustModel() == repo_model.CollaboratorCommitterTrustModel {
			committer = signer
		}
	} else {
		commitTreeOpts.NoGPGSign = true
	}
	if tmp.hasDefaultBranch {
		commitTreeOpts.Parents = []string{"HEAD"}
	}

	commitHash, err := git.CommitTree(ctx, tmp.gitRepo, doer.NewGitSig(), committer, tree.ID.String(), commitTreeOpts)
	if err != nil {
		return fmt.Errorf("CommitTree: %w", err)
	}

	if err := git.PushFromLocal(ctx, tmp.tmpPath, repo.WikiStorageRepo(), git.PushOptions{
		FromCommit: commitHash.String(),
		ToRefName:  git.BranchPrefix + repo.DefaultWikiBranch,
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
		return fmt.Errorf("failed to push: %w", err)
	}
	return nil
}

func prepareWikiRepoForEdit(ctx context.Context, repo *repo_model.Repository) (retTmpRepo *wikiTempRepo, retErr error) {
	tmpRepo := &wikiTempRepo{}
	defer func() {
		if retErr != nil && tmpRepo != nil {
			_ = tmpRepo.Close()
		}
	}()

	err := repo.MustNotBeArchived()
	if err != nil {
		return nil, err
	}

	if err = initWiki(ctx, repo); err != nil {
		return nil, fmt.Errorf("initWiki: %w", err)
	}

	tmpPath, _, cleanup, err := repo_module.CreateTemporaryGitRepo("update-wiki")
	if err != nil {
		return nil, err
	}
	tmpRepo.tmpPath = tmpPath
	tmpRepo.cleanup = append(tmpRepo.cleanup, cleanup)
	tmpRepo.hasDefaultBranch = git.IsBranchExist(ctx, repo.WikiStorageRepo(), repo.DefaultWikiBranch)
	cloneOpts := git.CloneRepoOptions{
		Bare: true, Shared: true,
		Branch: util.Iif(tmpRepo.hasDefaultBranch, repo.DefaultWikiBranch, ""),
	}

	if err := git.CloneRepoToLocal(ctx, repo.WikiStorageRepo(), tmpPath, cloneOpts); err != nil {
		return tmpRepo, fmt.Errorf("failed to clone wiki repository for %s: (%w)", repo.LogString(), err)
	}

	gitRepo, err := git.OpenRepositoryLocal(ctx, tmpPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open new temporary wiki repository for %s: %w", repo.LogString(), err)
	}
	tmpRepo.cleanup = append(tmpRepo.cleanup, func() { _ = gitRepo.Close() })

	if tmpRepo.hasDefaultBranch {
		if err := tmpRepo.gitRepo.ReadTreeToIndex(ctx, "HEAD"); err != nil {
			return nil, fmt.Errorf("unable to read HEAD tree to index in %s: %w", tmpRepo.gitRepo.LogString(), err)
		}
	}
	return tmpRepo, nil
}

func EditWikiPage(ctxWiki *WikiContext, doer *user_model.User, opts EditWikiPageOptions) (newGitPath string, _ error) {
	err := withWikiWorkingLockKey(ctxWiki, ctxWiki.Repo.ID, func(ctx context.Context) error {
		tmpRepo, err := prepareWikiRepoForEdit(ctx, ctxWiki.Repo)
		if err != nil {
			return err
		}
		defer tmpRepo.Close()

		newGitPath, err = TitleToGitPath(opts.NewGitDir, opts.WikiTitle, opts.FileExt)
		if err != nil {
			return err
		}

		// FIXME: check whether it is a renaming (new title matches old title), avoid overwriting
		newContent := opts.WikiContent
		if opts.OldGitPath != "" {
			// edit existing
			commit, err := tmpRepo.gitRepo.GetBranchCommit(ctx, "HEAD")
			if err != nil {
				return err
			}
			newContent, err = normalizeContent(ctx, tmpRepo.gitRepo, commit, opts.OldGitPath, newContent)
			if err != nil {
				return err
			}
			if err := tmpRepo.gitRepo.RemoveFilesFromIndex(ctx, opts.OldGitPath); err != nil {
				return err
			}
		} else {
			// add new
			newContent = util.NormalizeStringEOL(newContent)
		}

		// HINT: No lfs support at present
		objectHash, err := tmpRepo.gitRepo.HashObjectBytes(ctx, []byte(newContent))
		if err != nil {
			return err
		}

		if err := tmpRepo.gitRepo.AddObjectToIndex(ctx, "100644", objectHash, newGitPath); err != nil {
			return err
		}

		return tmpRepo.PushCommitToRepo(ctx, ctxWiki.Repo, doer, opts.CommitMessage)
	})
	return newGitPath, err
}

func normalizeContent(ctx context.Context, gitRepo *git.Repository, commit *git.Commit, oldFilename, newContent string) (string, error) {
	blob, err := commit.Tree().GetBlobByPath(ctx, gitRepo, oldFilename)
	if err != nil {
		return "", err
	}
	sample, err := blob.GetBlobContent(ctx, 4096)
	if err != nil {
		return "", err
	}
	useCRLF := strings.Contains(sample, "\r\n")
	newContent = util.NormalizeStringEOL(newContent)
	if useCRLF {
		newContent = strings.ReplaceAll(newContent, "\n", "\r\n")
	}
	return newContent, nil
}

func DeleteWikiEntry(ctx context.Context, doer *user_model.User, repo *repo_model.Repository, gitPath string) (err error) {
	return withWikiWorkingLockKey(ctx, repo.ID, func(ctx context.Context) error {
		tmpRepo, err := prepareWikiRepoForEdit(ctx, repo)
		if err != nil {
			return err
		}
		defer tmpRepo.Close()

		err = tmpRepo.gitRepo.RemoveFilesFromIndex(ctx, gitPath)
		if err != nil {
			return err
		}

		message := fmt.Sprintf("Delete %q", gitPath)
		return tmpRepo.PushCommitToRepo(ctx, repo, doer, message)
	})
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
