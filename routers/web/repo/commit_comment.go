// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/renderhelper"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup/markdown"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/services/context/upload"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
	"gitea.dev/services/gitdiff"
	repo_service "gitea.dev/services/repository"
)

// prepareCommitCommentPageContext prepares Go-typed template context and loads inline/general comments for a commit diff page.
func prepareCommitCommentPageContext(ctx *context.Context, commitID string, diff *gitdiff.Diff) {
	canAdd := ctx.IsSigned && !ctx.Repo.Repository.IsArchived && !setting.Repository.DisableCommitComments
	ctx.Data["CanAddCommitComment"] = canAdd
	ctx.Data["IsCommitCommentPage"] = true
	ctx.Data["NewCommentURL"] = fmt.Sprintf("%s/commit/%s/comments/new", ctx.Repo.RepoLink, commitID)
	ctx.Data["CommitCommentActionURL"] = fmt.Sprintf("%s/commit/%s/comments", ctx.Repo.RepoLink, commitID)
	ctx.Data["CanWriteCode"] = ctx.Repo.Permission.CanWrite(unit.TypeCode)
	ctx.Data["AllowedIssueReactions"] = setting.UI.Reactions
	ctx.Data["CanBlockUser"] = func(doer, blockee *user_model.User) bool {
		return doer != nil && blockee != nil && doer.ID != blockee.ID && !blockee.IsOrganization()
	}

	if canAdd {
		upload.AddUploadContext(ctx, "comment")
	}

	if diff == nil {
		return
	}

	generalComments, err := diff.LoadCommitComments(ctx, ctx.Repo.Repository, commitID)
	if err != nil {
		log.Error("LoadCommitComments(repo=%d, sha=%s): %v", ctx.Repo.Repository.ID, commitID, err)
		return
	}

	// Render markdown for all loaded inline and general comments
	renderCommitComment := func(c *issues_model.Comment) {
		if c.Content == "" {
			return
		}
		rctx := renderhelper.NewRenderContextRepoComment(ctx, ctx.Repo.Repository, renderhelper.RepoCommentOptions{
			FootnoteContextID: strconv.FormatInt(c.ID, 10),
		})
		rendered, err := markdown.RenderString(rctx, c.Content)
		if err != nil {
			log.Error("markdown.RenderString(comment=%d): %v", c.ID, err)
			return
		}
		c.RenderedContent = rendered
	}

	for _, file := range diff.Files {
		for _, section := range file.Sections {
			for _, line := range section.Lines {
				for _, c := range line.Comments {
					renderCommitComment(c)
				}
			}
		}
	}
	for _, c := range generalComments {
		renderCommitComment(c)
	}
	ctx.Data["CommitGeneralComments"] = generalComments
}

// RenderNewCommitCommentForm renders the inline comment form for a commit diff line.
func RenderNewCommitCommentForm(ctx *context.Context) {
	if setting.Repository.DisableCommitComments {
		ctx.HTTPError(http.StatusForbidden, "commit comments are disabled")
		return
	}
	commitID := ctx.PathParam("sha")
	commit, err := ctx.Repo.GitRepo.GetCommit(ctx, commitID)
	if err != nil {
		ctx.NotFound()
		return
	}
	fullSHA := commit.ID.String()
	ctx.Data["CommitID"] = fullSHA
	ctx.Data["IsCommitCommentPage"] = true
	ctx.Data["CanAddCommitComment"] = true
	ctx.Data["CommitCommentActionURL"] = fmt.Sprintf("%s/commit/%s/comments", ctx.Repo.RepoLink, fullSHA)
	upload.AddUploadContext(ctx, "comment")
	ctx.HTML(http.StatusOK, tplNewComment)
}

// CreateCommitComment handles creating an inline or general comment on a commit.
func CreateCommitComment(ctx *context.Context) {
	if setting.Repository.DisableCommitComments {
		ctx.HTTPError(http.StatusForbidden, "commit comments are disabled")
		return
	}

	form := web.GetForm[*forms.CommitCommentForm](ctx)
	commitID := ctx.PathParam("sha")
	commit, err := ctx.Repo.GitRepo.GetCommit(ctx, commitID)
	if err != nil {
		ctx.NotFound()
		return
	}
	fullSHA := commit.ID.String()

	var signedLine int64
	isInline := form.TreePath != "" || form.Line != 0
	if isInline {
		diff, err := gitdiff.GetDiffForRender(ctx, ctx.Repo.RepoLink, ctx.Repo.GitRepo, &gitdiff.DiffOptions{
			DiffCommonOptions: gitdiff.DiffCommonOptions{
				AfterCommitID: fullSHA,
			},
			MaxLines:          setting.Git.MaxGitDiffLines,
			MaxLineCharacters: setting.Git.MaxGitDiffLineCharacters,
			MaxFiles:          setting.Git.MaxGitDiffFiles,
		}, form.TreePath)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		var ok bool
		signedLine, ok = diff.ValidateCommitCommentTarget(form.TreePath, form.Side, form.Line)
		if !ok {
			ctx.HTTPError(http.StatusUnprocessableEntity, "invalid diff target path or line")
			return
		}
	}

	attachments := util.Iif(setting.Attachment.Enabled, form.Files, nil)
	comment, err := repo_service.CreateCommitComment(ctx, ctx.Doer, ctx.Repo.Repository, fullSHA, form.TreePath, signedLine, form.Content, "", attachments)
	if err != nil {
		if errors.Is(err, user_model.ErrBlockedUser) {
			ctx.JSONError(ctx.Tr("repo.issues.comment.blocked_user"))
		} else if errors.Is(err, util.ErrPermissionDenied) {
			ctx.HTTPError(http.StatusForbidden, err.Error())
		} else if errors.Is(err, util.ErrInvalidArgument) {
			ctx.HTTPError(http.StatusBadRequest, err.Error())
		} else {
			ctx.ServerErrorAuto(err)
		}
		return
	}

	if !isInline {
		ctx.Redirect(fmt.Sprintf("%s/commit/%s#%s", ctx.Repo.RepoLink, fullSHA, comment.HashTag()))
		return
	}

	// Reload all comments on this (TreePath, signedLine) so the conversation holder refreshes cleanly
	inlineMap, _, err := issues_model.FetchCommitCodeComments(ctx, ctx.Repo.Repository, fullSHA)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	lineComments := inlineMap[form.TreePath][signedLine]
	for _, c := range lineComments {
		if c.Content == "" {
			continue
		}
		rctx := renderhelper.NewRenderContextRepoComment(ctx, ctx.Repo.Repository, renderhelper.RepoCommentOptions{
			FootnoteContextID: strconv.FormatInt(c.ID, 10),
		})
		if rendered, err := markdown.RenderString(rctx, c.Content); err == nil {
			c.RenderedContent = rendered
		}
	}

	ctx.Data["CommitID"] = fullSHA
	ctx.Data["IsCommitCommentPage"] = true
	ctx.Data["CanAddCommitComment"] = true
	ctx.Data["CommitCommentActionURL"] = fmt.Sprintf("%s/commit/%s/comments", ctx.Repo.RepoLink, fullSHA)
	ctx.Data["CanWriteCode"] = ctx.Repo.Permission.CanWrite(unit.TypeCode)
	ctx.Data["AllowedIssueReactions"] = setting.UI.Reactions
	ctx.Data["CanBlockUser"] = func(doer, blockee *user_model.User) bool {
		return doer != nil && blockee != nil && doer.ID != blockee.ID && !blockee.IsOrganization()
	}
	ctx.Data["comments"] = lineComments
	upload.AddUploadContext(ctx, "comment")
	ctx.HTML(http.StatusOK, tplDiffConversation)
}
