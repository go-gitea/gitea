// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package private

import (
	"net/http"

	"gitea.dev/modules/private"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/web"
	gitea_context "gitea.dev/services/context"
	"gitea.dev/services/githook"
)

// HookPostReceive updates services and users
func HookPostReceive(ctx *gitea_context.PrivateContext) {
	opts := web.GetForm[*private.HookOptions](ctx)
	if opts.IsWiki {
		setting.PanicInDevOrTesting("wiki hook-post-receive is not supported")
		return
	}
	if !loadContextDoerPermission(ctx, opts.UserID, opts.UserExtDoerData) {
		return
	}

	receiveOpts := &githook.ReceiveOptions{
		HookOptions: *opts,
		Repo:        ctx.Repo.Repository,
		GitRepo:     ctx.Repo.GitRepo,
		Doer:        ctx.Doer,
		Permission:  ctx.Repo.Permission,
	}
	wasEmpty := ctx.Repo.Repository.IsEmpty
	githook.PostReceive(ctx, receiveOpts)
	result, err := githook.PullRequestLinks(ctx, receiveOpts, wasEmpty)
	if err != nil {
		ctx.PrivateInternalErrorf("%v", err)
		return
	}
	ctx.JSON(http.StatusOK, result)
}
