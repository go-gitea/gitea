// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package private

import (
	"gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/user"
	"gitea.dev/modules/git"
	"gitea.dev/modules/private"
	"gitea.dev/modules/web"
	gitea_context "gitea.dev/services/context"
)

// This file contains common functions relating to setting the Repository for the internal routes

// RepoAssignment assigns the repository git was started for, the hook options must be bound before
func RepoAssignment(ctx *gitea_context.PrivateContext) {
	repo, err := repo_model.GetRepositoryByID(ctx, web.GetForm[*private.HookOptions](ctx).RepoID)
	if err != nil {
		ctx.PrivateInternalErrorf("Failed to get repository: %s/%s Error: %v", ctx.PathParam("owner"), ctx.PathParam("repo"), err)
		return
	}

	ctx.Repo = &gitea_context.Repository{Repository: repo}
	ctx.Repo.GitRepo, err = git.RepositoryFromRequestContext(ctx, repo)
	if err != nil {
		ctx.PrivateInternalErrorf("Failed to open repository: %s Error: %v", repo.FullName(), err)
		return
	}
}

func loadContextDoerPermission(ctx *gitea_context.PrivateContext, userID int64, extDoerData string) bool {
	if ctx.Doer != nil {
		return true
	}
	doer, err := user.GetDoerPermissionUser(ctx, userID, extDoerData)
	if err != nil {
		ctx.PrivateInternalErrorf("Failed to get user: %d, error: %v", userID, err)
		return false
	}
	ctx.Doer = doer
	ctx.Repo.Permission, err = access.GetDoerRepoPermission(ctx, ctx.Repo.Repository, doer)
	if err != nil {
		ctx.PrivateInternalErrorf("Failed to get permission for user: %d, error: %v", userID, err)
		return false
	}
	return true
}
