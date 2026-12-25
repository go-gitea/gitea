// Copyright 2014 The Gogs Authors. All rights reserved.
// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package common

import (
	"cmp"
	"errors"
	"net/http"
	"path"
	"strings"

	"gitea.dev/models/renderhelper"
	"gitea.dev/models/repo"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/markup/markdown"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	"gitea.dev/services/context"
)

// RenderMarkup renders markup text for the /markup and /markdown endpoints
func RenderMarkup(ctx *context.Base, ctxRepo *context.Repository, mode, text, urlPathContext, filePath string) {
	// urlPathContext format is "/subpath/{user}/{repo}/src/{branch, commit, tag}/{identifier/path}/{file/dir}"
	// filePath is the path of the file to render if the end user is trying to preview a repo file (mode == "file")
	// filePath will be used as RenderContext.RelativePath

	// TODO: MARKUP-RENDER-CONTEXT: this logic is unnecessarily complicated.
	//  Ideally: the "file path" should not appear in the "url path context", but it needs a lot of refactoring to achieve that
	// for example, when previewing file "/gitea/owner/repo/src/branch/features/feat-123/doc/CHANGE.md", then filePath is "doc/CHANGE.md"
	// and the urlPathContext is "/gitea/owner/repo/src/branch/features/feat-123/doc"

	ctx.SetHeaderContentSecurityPolicyGeneral()

	if int64(len(text)) > setting.UI.MaxDisplayFileSize { // the same limit as for rendering files
		renderMarkupError(ctx, markup.ErrRenderedContentTooLarge)
		return
	}

	if mode == "" || mode == "markdown" {
		// raw Markdown doesn't do any special handling
		// TODO: raw markdown doesn't do any link processing, so "urlPathContext" doesn't take effect
		rctx := renderhelper.NewRenderContextSimpleDocument(ctx, urlPathContext).WithUseAbsoluteLink(true).
			WithMarkupType(markdown.MarkupName)
		rendered, err := markdown.RenderRawString(rctx, text)
		if err == nil {
			_, err = ctx.Write(util.UnsafeStringToBytes(rendered))
		}
		if err != nil {
			renderMarkupError(ctx, err)
		}
		return
	}

	// Ideally, this handler should be called with RepoAssignment and get the related repo from context "/owner/repo/markup"
	// then render could use the repo to do various things (the permission check has passed)
	//
	// However, this handler is also exposed as "/markup" without any repo context,
	// then since there is no permission check, so we can't use the repo from "context" parameter,
	// in this case, only the "path" information could be used which doesn't cause security problems.
	var repoModel *repo.Repository
	if ctxRepo != nil {
		repoModel = ctxRepo.Repository
	}
	var repoOwnerName, repoName, refPath, treePath string
	repoLinkPath := strings.TrimPrefix(urlPathContext, setting.AppSubURL+"/")
	fields := strings.SplitN(repoLinkPath, "/", 5)
	if len(fields) == 5 && fields[2] == "src" && (fields[3] == "branch" || fields[3] == "commit" || fields[3] == "tag") {
		// absolute base prefix is something like "https://host/subpath/{user}/{repo}"
		repoOwnerName, repoName = fields[0], fields[1]
		treePath = path.Dir(filePath)                       // it is "doc" if filePath is "doc/CHANGE.md"
		refPath = strings.Join(fields[3:], "/")             // it is "branch/features/feat-12/doc"
		refPath = strings.TrimSuffix(refPath, "/"+treePath) // now we get the correct branch path: "branch/features/feat-12"
		refPath = util.PathEscapeSegments(refPath)
	} else if fields = strings.SplitN(repoLinkPath, "/", 3); len(fields) == 2 {
		repoOwnerName, repoName = fields[0], fields[1]
	}

	var rctx *markup.RenderContext
	switch mode {
	case "gfm": // legacy mode
		rctx = renderhelper.NewRenderContextRepoFile(ctx, repoModel, renderhelper.RepoFileOptions{
			DeprecatedOwnerName: repoOwnerName, DeprecatedRepoName: repoName,
			CurrentRefSubURL: refPath, CurrentTreePath: treePath,
		})
		rctx = rctx.WithMarkupType(markdown.MarkupName)
	case "comment":
		rctx = renderhelper.NewRenderContextRepoComment(ctx, repoModel, renderhelper.RepoCommentOptions{
			DeprecatedOwnerName: repoOwnerName,
			DeprecatedRepoName:  repoName,
			FootnoteContextID:   "preview",
		})
		rctx = rctx.WithMarkupType(markdown.MarkupName)
		rctx.RenderOptions.CodeSuggestion = new(CodeSuggestionAnchorFromForm(ctx))
	case "wiki":
		rctx = renderhelper.NewRenderContextRepoWiki(ctx, repoModel, renderhelper.RepoWikiOptions{DeprecatedOwnerName: repoOwnerName, DeprecatedRepoName: repoName})
		rctx = rctx.WithMarkupType(markdown.MarkupName)
	case "file":
		rctx = renderhelper.NewRenderContextRepoFile(ctx, repoModel, renderhelper.RepoFileOptions{
			DeprecatedOwnerName: repoOwnerName, DeprecatedRepoName: repoName,
			CurrentRefSubURL: refPath, CurrentTreePath: treePath,
		})
		rctx = rctx.WithMarkupType("").WithRelativePath(filePath) // render the repo file content by its extension
	default:
		ctx.HTTPError(http.StatusUnprocessableEntity, "unsupported render mode: "+mode)
		return
	}
	rctx = rctx.WithUseAbsoluteLink(true)
	if err := markup.Render(rctx, strings.NewReader(text), ctx.Resp); err != nil {
		renderMarkupError(ctx, err)
	}
}

func renderMarkupError(ctx *context.Base, err error) {
	if errors.Is(err, util.ErrInvalidArgument) {
		ctx.HTTPError(http.StatusUnprocessableEntity, err.Error())
	} else if errors.Is(err, markup.ErrRenderedContentTooLarge) {
		msg, code := util.ErrorUnwrapForUser(markup.ErrRenderedContentTooLarge)
		ctx.HTTPError(code, msg)
	} else {
		log.Error("RenderMarkup: %v", err)
		ctx.HTTPError(http.StatusInternalServerError, "failed to render markup")
	}
}

func CodeSuggestionAnchorFromForm(ctx *context.Base) markup.CodeSuggestionAnchor {
	line := uint64(ctx.FormInt64("line"))
	return markup.CodeSuggestionAnchor{
		CommitID:  ctx.FormString("commit_id"),
		FilePath:  ctx.FormString("path"),
		StartLine: cmp.Or(uint64(ctx.FormInt64("start_line")), line),
		EndLine:   line,
	}
}
