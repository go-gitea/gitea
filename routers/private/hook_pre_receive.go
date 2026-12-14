// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package private

import (
	"errors"
	"net/http"

	"gitea.dev/modules/private"
	"gitea.dev/modules/web"
	gitea_context "gitea.dev/services/context"
	"gitea.dev/services/githook"
)

// respondHookError responds with the user message of a hook rejection, or as an internal error
func respondHookError(ctx *gitea_context.PrivateContext, err error) {
	if hookErr, ok := errors.AsType[*githook.Error](err); ok {
		if hookErr.UserMsg != "" {
			ctx.PrivateUserErrorf(hookErr.Status, "%s", hookErr.UserMsg)
		} else {
			ctx.PrivateInternalErrorf("%v", hookErr.Err)
		}
		return
	}
	ctx.PrivateUserErrorAuto(err)
}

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
		respondHookError(ctx, err)
		return
	}
	ctx.PlainText(http.StatusOK, "ok")
}
