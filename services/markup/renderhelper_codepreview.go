// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"bufio"
	"context"
	"errors"
	"html/template"
	"io"
	"strings"

	"gitea.dev/models/perm/access"
	"gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/modules/charset"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/languagestats"
	"gitea.dev/modules/indexer/code"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	gitea_context "gitea.dev/services/context"
)

var (
	maxCodePreviewsPerRequest = 20         // up to 10 MiB of preview HTML per request
	maxCodePreviewSize        = 64 * 1024  // fits 140 lines averaging 450 bytes each
	maxCodePreviewOutputSize  = 512 * 1024 // allows 8x expansion for highlighting and HTML markup
)

type codePreviewCountKey struct{}

func renderRepoFileCodePreview(ctx context.Context, opts markup.RenderCodePreviewOptions) (template.HTML, error) {
	opts.LineStop = max(opts.LineStop, opts.LineStart)
	lineCount := opts.LineStop - opts.LineStart + 1
	if lineCount <= 0 || lineCount > 140 /* GitHub at most show 140 lines */ {
		lineCount = 10
		opts.LineStop = opts.LineStart + lineCount
	}

	webCtx := gitea_context.GetWebContext(ctx)
	if webCtx == nil {
		return "", errors.New("context is not a web context")
	}
	previewCount, _ := webCtx.GetContextValue(codePreviewCountKey{}).(int)
	if previewCount >= maxCodePreviewsPerRequest {
		return "", nil
	}
	webCtx.SetContextValue(codePreviewCountKey{}, previewCount+1) // failed lookups also cost a database query
	doer := webCtx.Doer

	dbRepo, err := repo.GetRepositoryByOwnerAndName(ctx, opts.OwnerName, opts.RepoName)
	if err != nil {
		return "", err
	}

	perms, err := access.GetDoerRepoPermission(ctx, dbRepo, doer)
	if err != nil {
		return "", err
	}
	if !perms.CanRead(unit.TypeCode) {
		return "", util.ErrPermissionDenied
	}

	gitRepo, err := git.OpenRepository(ctx, dbRepo)
	if err != nil {
		return "", err
	}
	defer gitRepo.Close()

	commit, err := gitRepo.GetCommit(ctx, opts.CommitID)
	if err != nil {
		return "", err
	}

	language, _ := languagestats.GetFileLanguage(ctx, gitRepo, opts.CommitID, opts.FilePath)
	blob, err := commit.GetBlobByPath(ctx, gitRepo, opts.FilePath)
	if err != nil {
		return "", err
	}

	if blob.Size(ctx) > setting.UI.MaxDisplayFileSize {
		return "", nil
	}

	dataRc, err := blob.DataAsync(ctx)
	if err != nil {
		return "", err
	}
	defer dataRc.Close()

	reader := bufio.NewReaderSize(dataRc, maxCodePreviewSize+1)
	for i := 1; i < opts.LineStart; {
		if _, err := reader.ReadSlice('\n'); err == nil {
			i++
		} else if err != bufio.ErrBufferFull {
			return "", err
		}
	}

	lineNums := make([]int, 0, lineCount)
	var source strings.Builder
	for i := opts.LineStart; i <= opts.LineStop; i++ {
		line, err := reader.ReadSlice('\n')
		if source.Len()+len(line) > maxCodePreviewSize {
			return "", nil
		}
		if err != nil && err != io.EOF {
			return "", err
		}
		if len(line) == 0 {
			break
		}

		lineNums = append(lineNums, i)
		source.Write(line)
	}
	realLineStop := max(opts.LineStart, opts.LineStart+len(lineNums)-1)
	highlightLines := code.HighlightSearchResultCode(opts.FilePath, language, lineNums, source.String())

	escapeStatus := &charset.EscapeStatus{}
	lineEscapeStatus := make([]*charset.EscapeStatus, len(highlightLines))
	for i, hl := range highlightLines {
		lineEscapeStatus[i], hl.FormattedContent = charset.EscapeControlHTML(hl.FormattedContent, webCtx.Base.Locale, charset.EscapeOptionsForView())
		escapeStatus.Combine(lineEscapeStatus[i])
	}

	preview, err := webCtx.RenderToHTML("base/markup_codepreview", map[string]any{
		"FullURL":          opts.FullURL,
		"FilePath":         opts.FilePath,
		"LineStart":        opts.LineStart,
		"LineStop":         realLineStop,
		"RepoName":         opts.RepoName,
		"RepoLink":         dbRepo.Link(),
		"CommitID":         opts.CommitID,
		"HighlightLines":   highlightLines,
		"EscapeStatus":     escapeStatus,
		"LineEscapeStatus": lineEscapeStatus,
	})
	if err == nil && len(preview) > maxCodePreviewOutputSize {
		return "", nil
	}
	return preview, err
}
