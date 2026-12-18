// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package common

import (
	"bytes"
	"io"
	"net/http"
	"path"
	"strings"

	"gitea.dev/modules/htmlutil"
	"gitea.dev/modules/httplib"
	"gitea.dev/modules/log"
	"gitea.dev/modules/public"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/typesniffer"
	"gitea.dev/modules/util"
	"gitea.dev/services/context"
)

func previewContentType(filename string, st typesniffer.SniffedType) string {
	switch ext := strings.ToLower(path.Ext(filename)); ext {
	case ".css", ".htm", ".html", ".js", ".mjs":
		return public.DetectWellKnownMimeType(ext)
	}
	if st.IsTextPlain() {
		return "text/plain; charset=utf-8"
	}
	return st.GetMimeType()
}

func insertPreviewHelperScript(buf []byte) []byte {
	addHeadTag := false
	lowerBuf := bytes.ToLower(buf)

	// try after "<head>"
	pos := bytes.Index(lowerBuf, []byte("<head"))
	if pos != -1 {
		pos1 := bytes.Index(lowerBuf[pos:], []byte(">"))
		if pos1 != -1 {
			pos += pos1 + 1
		}
	}

	// try before "<body>"
	if pos == -1 {
		pos = bytes.Index(lowerBuf, []byte("<body"))
		if pos != -1 {
			addHeadTag = true
		}
	}

	// try after "<html>"
	if pos == -1 {
		pos = bytes.Index(lowerBuf, []byte("<html"))
		if pos != -1 {
			pos1 := bytes.Index(lowerBuf[pos:], []byte(">"))
			if pos1 != -1 {
				pos += pos1 + 1
				addHeadTag = true
			}
		}
	}

	helperScript := htmlutil.HTMLFormat(`<script crossorigin src="%s"></script>`, public.AssetURI("web_src/js/external-render-helper.ts"))
	if addHeadTag {
		helperScript = "<head>" + helperScript + "</head>"
	}

	if pos == -1 {
		// if no valid insertion point was found, prepend the script to the content
		return append([]byte(helperScript), buf...)
	}
	ret := append(append([]byte(nil), buf[:pos]...), []byte(helperScript)...)
	ret = append(ret, buf[pos:]...)
	return ret
}

// ServeSandboxedPreview serves a previewable file for a sandboxed frame, size must be the exact content length.
// A non-empty csp replaces the default sandbox-only policy.
func ServeSandboxedPreview(ctx *context.Base, filePath string, reader io.Reader, size int64, csp string) {
	if size < 0 || size > setting.UI.MaxDisplayFileSize {
		ctx.HTTPError(http.StatusRequestEntityTooLarge, "file is too large to preview, please download it instead")
		return
	}
	reader = io.LimitReader(reader, size) // avoid reading more than the expected size

	headBuf, err := util.ReadWithLimit(reader, 8*1024) // will try to find HTML head  in this buffer
	if err != nil {
		log.Error("ServeSandboxedPreview: ReadWithLimit: %v", err)
		ctx.HTTPError(http.StatusInternalServerError)
		return
	}
	st := typesniffer.DetectContentType(headBuf)
	if !st.IsText() && !st.IsImage() && !st.IsPDF() {
		ctx.HTTPError(http.StatusUnsupportedMediaType, "preview is not supported for this file type")
		return
	}

	contentType := previewContentType(filePath, st)
	if strings.HasPrefix(contentType, "text/html") {
		headBuf = insertPreviewHelperScript(headBuf)
	}
	httplib.ServeSetHeaders(ctx.Resp, httplib.ServeHeaderOptions{
		Filename:           filePath,
		ContentDisposition: httplib.ContentDispositionInline,
		ContentType:        contentType,
	})
	if csp != "" {
		ctx.Resp.Header().Set("Content-Security-Policy", csp)
	}
	ctx.Resp.Header().Set("Access-Control-Allow-Origin", "*") // module scripts and fetch() from the sandboxed opaque origin need CORS
	_, _ = io.Copy(ctx.Resp, io.MultiReader(bytes.NewReader(headBuf), reader))
}
