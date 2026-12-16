// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package private

import (
	"net/http"

	"gitea.dev/modules/private"
	"gitea.dev/modules/web"
	gitea_context "gitea.dev/services/context"
	"gitea.dev/services/githook"
)

// HookPreReceive checks whether a individual commit is acceptable
func HookPreReceive(ctx *gitea_context.PrivateContext) {
	opts := web.GetForm[*private.HookOptions](ctx)
	if !loadContextDoerPermission(ctx, opts.UserID, opts.UserExtDoerData) {
		return
	}

	if err := githook.PreReceive(ctx, &githook.PreReceiveOptions{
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
