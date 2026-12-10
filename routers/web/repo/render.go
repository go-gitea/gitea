// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"path"

	"gitea.dev/models/renderhelper"
	"gitea.dev/modules/git"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/setting"
	"gitea.dev/services/context"
)

// RenderFile renders a file by repos path
func RenderFile(ctx *context.Context) {
	var blob *git.Blob
	var err error
	if ctx.Repo.TreePath != "" {
		blob, err = ctx.Repo.Commit.GetBlobByPath(ctx, ctx.Repo.GitRepo, ctx.Repo.TreePath)
	} else {
		blob, err = ctx.Repo.GitRepo.GetBlob(ctx.PathParam("sha"))
	}
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	// external command renderers don't limit their input, same limit as the file view which embeds this page
	if blob.Size(ctx) >= setting.UI.MaxDisplayFileSize { // checked before opening, closing a blob reader reads the blob to its end
		http.Error(ctx.Resp, "File is too large to be rendered", http.StatusRequestEntityTooLarge)
		return
	}

	buf, dataRc, fInfo, err := getFileReader(ctx, ctx.Repo.Repository.ID, blob)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	defer dataRc.Close()
	if fInfo.blobOrLfsSize >= setting.UI.MaxDisplayFileSize {
		http.Error(ctx.Resp, "File is too large to be rendered", http.StatusRequestEntityTooLarge)
		return
	}

	rctx := renderhelper.NewRenderContextRepoFile(ctx, ctx.Repo.Repository, renderhelper.RepoFileOptions{
		CurrentRefSubURL: ctx.Repo.RefTypeNameSubURL(),
		CurrentTreePath:  path.Dir(ctx.Repo.TreePath),
	}).WithRelativePath(ctx.Repo.TreePath).WithStandalonePage(markup.StandalonePageOptions{
		CurrentWebTheme:   ctx.TemplateContext.CurrentWebTheme(),
		RenderQueryString: ctx.Req.URL.RawQuery,
	})
	renderer, rendererInput, err := rctx.DetectMarkupRendererByReader(io.MultiReader(bytes.NewReader(buf), dataRc))
	if err != nil {
		http.Error(ctx.Resp, "Unable to find renderer", http.StatusBadRequest)
		return
	}

	extRenderer, ok := renderer.(markup.ExternalRenderer)
	if !ok {
		http.Error(ctx.Resp, "Unable to get external renderer", http.StatusBadRequest)
		return
	}

	// To render PDF in iframe, the sandbox must NOT be used (iframe & CSP header).
	// Chrome blocks the PDF rendering when sandboxed, even if all "allow-*" are set.
	// HINT: PDF-RENDER-SANDBOX: PDF won't render in sandboxed context
	extRendererOpts := extRenderer.GetExternalRendererOptions()
	if extRendererOpts.ContentSandbox != "" {
		ctx.Resp.Header().Add("Content-Security-Policy", "sandbox "+extRendererOpts.ContentSandbox)
	} else {
		// if no sandbox, just apply the same CSP as a general Gitea web page
		ctx.SetHeaderContentSecurityPolicyGeneral()
	}

	err = markup.RenderWithRenderer(rctx, renderer, rendererInput, ctx.Resp)
	if errors.Is(err, markup.ErrRenderedContentTooLarge) {
		http.Error(ctx.Resp, "File is too large to be rendered", http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		log.Error("Failed to render file %q: %v", ctx.Repo.TreePath, err)
		http.Error(ctx.Resp, "Failed to render file", http.StatusInternalServerError)
	}
}
