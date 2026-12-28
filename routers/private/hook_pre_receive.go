// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package private

import (
	"net/http"
	"strings"

	"gitea.dev/modules/private"
	"gitea.dev/modules/web"
	gitea_context "gitea.dev/services/context"
	"gitea.dev/services/githook"
)

// HookPreReceive checks whether a individual commit is acceptable
func HookPreReceive(ctx *gitea_context.PrivateContext) {
	opts := web.GetForm[*private.HookOptions](ctx)
	ownerName, repoName := ctx.PathParam("owner"), ctx.PathParam("repo")
	if !strings.EqualFold(ctx.Repo.Repository.FullName(), ownerName+"/"+repoName) { // git opened it by name, which can belong to another repository by now
		ctx.PrivateUserErrorf(http.StatusConflict, "Repository %s/%s was renamed or transferred during the push", ownerName, repoName)
		return
	}
	if !loadContextDoerPermission(ctx, opts.UserID, opts.UserExtDoerData) {
		return
	}

	if err := githook.PreReceive(ctx, &githook.ReceiveOptions{
		HookOptions: *opts,
		Repo:        ctx.Repo.Repository,
		GitRepo:     ctx.Repo.GitRepo,
		Doer:        ctx.Doer,
		Permission:  ctx.Repo.Permission,
	}); err != nil {
		ctx.PrivateUserErrorAuto(err)
		return
	}
	ctx.PlainText(http.StatusOK, "ok")
}
