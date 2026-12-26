// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package shared

import (
	"net/http"

	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/services/context"
)

// PinRepo pins the repository of the path to the profile of owner
func PinRepo(ctx *context.APIContext, owner *user_model.User) {
	repo := getPinRepo(ctx, owner)
	if ctx.Written() {
		return
	}
	if err := repo_model.PinRepo(ctx, owner, repo.ID); err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	ctx.Status(http.StatusNoContent)
}

// UnpinRepo unpins the repository of the path from the profile of owner
func UnpinRepo(ctx *context.APIContext, owner *user_model.User) {
	repo := getPinRepo(ctx, owner)
	if ctx.Written() {
		return
	}
	if err := repo_model.UnpinRepo(ctx, owner.ID, repo.ID); err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	ctx.Status(http.StatusNoContent)
}

// MovePinnedRepo moves the repository of the path to a new position on the profile of owner
func MovePinnedRepo(ctx *context.APIContext, owner *user_model.User) {
	repo := getPinRepo(ctx, owner)
	if ctx.Written() {
		return
	}
	if err := repo_model.MovePinnedRepo(ctx, owner, repo.ID, ctx.PathParamInt("position")); err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	ctx.Status(http.StatusNoContent)
}

// getPinRepo resolves the path's repository: an organization can only pin its own repositories, a user any they can read
func getPinRepo(ctx *context.APIContext, owner *user_model.User) *repo_model.Repository {
	if !owner.IsOrganization() {
		return ctx.Repo.Repository // loaded by repoAssignment, which checked that the doer can read it
	}
	repo, err := repo_model.GetRepositoryByName(ctx, owner.ID, ctx.PathParam("repo"))
	if err != nil {
		ctx.APIErrorAuto(err)
		return nil
	}
	return repo
}
