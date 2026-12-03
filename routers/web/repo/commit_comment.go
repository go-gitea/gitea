// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"errors"
	"net/http"

	issues_model "gitea.dev/models/issues"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/util"
	"gitea.dev/services/context"
	issue_service "gitea.dev/services/issue"
)

const tplCommitCommentThread templates.TplName = "repo/comment/commit_thread"

func RenderNewCommitCommentForm(ctx *context.Context) {
	if !canAddCommitComment(ctx) {
		ctx.NotFound()
		return
	}
	prepareCommitCommentTemplateData(ctx, ctx.PathParam("sha"))
	ctx.HTML(http.StatusOK, tplNewComment)
}

func CreateCommitComment(ctx *context.Context) {
	if !canAddCommitComment(ctx) {
		ctx.NotFound()
		return
	}
	content := ctx.FormString("content")
	treePath := ctx.FormString("path")
	side := ctx.FormString("side")
	line := ctx.FormInt64("line")
	if content == "" || treePath != "" && (line <= 0 || side != "previous" && side != "proposed") {
		ctx.HTTPError(http.StatusBadRequest)
		return
	}
	if treePath == "" {
		line = 0
	} else if side == "previous" {
		line = -line
	}

	commit, err := ctx.Repo.GitRepo.GetCommit(ctx, ctx.PathParam("sha"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if _, err := issue_service.CreateCommitComment(ctx, ctx.Doer, ctx.Repo.Repository, commit, treePath, line, content, util.Iif(setting.Attachment.Enabled, ctx.FormStrings("files"), nil)); errors.Is(err, user_model.ErrBlockedUser) {
		ctx.JSONError(ctx.Tr("repo.issues.comment.blocked_user"))
		return
	} else if errors.Is(err, util.ErrUnprocessableContent) {
		ctx.HTTPError(http.StatusBadRequest, err.Error())
		return
	} else if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	comments, err := issues_model.FetchCommitCodeCommentsByLine(ctx, ctx.Repo.Repository, commit.ID.String(), treePath, line)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	prepareCommitCommentTemplateData(ctx, commit.ID.String())
	ctx.Data["comments"] = comments
	ctx.HTML(http.StatusOK, util.Iif(treePath == "", tplCommitCommentThread, tplDiffConversation))
}
