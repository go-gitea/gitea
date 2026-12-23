// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package wiki

import (
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/modules/git"
	"gitea.dev/modules/reqctx"
	"gitea.dev/modules/translation"
)

type WikiContext struct { //nolint:revive // export stutter
	reqctx.RequestContext
	Repo       *repo_model.Repository
	Locale     translation.Locale
	config     *repo_model.WikiConfig
	gitRepo    *git.Repository
	headCommit *git.Commit
}

func (ctx *WikiContext) GitRepo() (*git.Repository, error) {
	if ctx.gitRepo == nil {
		gitRepo, err := git.RepositoryFromRequestContext(ctx, ctx.Repo.WikiStorageRepo())
		if err != nil {
			return nil, err
		}
		ctx.gitRepo = gitRepo
	}
	return ctx.gitRepo, nil
}

func (ctx *WikiContext) MustGitRepo() *git.Repository {
	if ctx.gitRepo == nil {
		panic("GitRepo can only be called after GitRepo has been initialized")
	}
	return ctx.gitRepo
}

func (ctx *WikiContext) HeadCommit() (*git.Repository, *git.Commit, error) {
	if ctx.headCommit == nil {
		gitRepo, err := ctx.GitRepo()
		if err != nil {
			return nil, nil, err
		}
		commit, errCommit := gitRepo.GetBranchCommit(ctx, ctx.Repo.DefaultWikiBranch)
		if git.IsErrNotExist(errCommit) {
			// if the default branch recorded in database is out of sync, then re-sync it
			gitRepoDefaultBranch, errBranch := git.GetDefaultBranch(ctx, ctx.Repo.WikiStorageRepo())
			if errBranch != nil {
				return nil, nil, errBranch
			}
			// update the default branch in the database
			errDb := repo_model.UpdateRepositoryColsNoAutoTime(ctx, &repo_model.Repository{ID: ctx.Repo.ID, DefaultWikiBranch: gitRepoDefaultBranch}, "default_wiki_branch")
			if errDb != nil {
				return nil, nil, errDb
			}
			ctx.Repo.DefaultWikiBranch = gitRepoDefaultBranch
			// retry to get the commit from the correct default branch
			commit, errCommit = ctx.gitRepo.GetBranchCommit(ctx, ctx.Repo.DefaultWikiBranch)
		}
		if errCommit != nil {
			return nil, nil, errCommit
		}
		ctx.headCommit = commit
	}
	return ctx.gitRepo, ctx.headCommit, nil
}

func NewWikiContext(ctx reqctx.RequestContext, repo *repo_model.Repository, locale translation.Locale) *WikiContext {
	config := repo.MustGetUnit(ctx, unit.TypeWiki).WikiConfig()
	return &WikiContext{RequestContext: ctx, Repo: repo, Locale: locale, config: config}
}
