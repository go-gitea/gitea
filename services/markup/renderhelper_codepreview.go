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
	maxCodePreviewsPerRequest = 20
	maxCodePreviewSize        = 64 * 1024
	maxCodePreviewOutputSize  = 512 * 1024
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
	webCtx.SetContextValue(codePreviewCountKey{}, previewCount+1) // Failed lookups count toward the request budget.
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
		return "", errors.New("file is too large")
	}

	dataRc, err := blob.DataAsync(ctx)
	if err != nil {
		return "", err
	}
	defer dataRc.Close()

	reader := bufio.NewReader(dataRc)
	for i := 1; i < opts.LineStart; i++ {
		if _, err = reader.ReadBytes('\n'); err != nil {
			return "", err
		}
	}

	previewReader := bufio.NewReader(io.LimitReader(reader, int64(maxCodePreviewSize)+1))
	lineNums := make([]int, 0, lineCount)
	lineCodes := make([]string, 0, lineCount)
	previewSize := 0
	for i := opts.LineStart; i <= opts.LineStop; i++ {
		line, err := previewReader.ReadString('\n')
		if err != nil && line == "" {
			break
		}
		if previewSize += len(line); previewSize > maxCodePreviewSize {
			return "", util.ErrorWrap(util.ErrContentTooLarge, "code preview is too large")
		}

		lineNums = append(lineNums, i)
		lineCodes = append(lineCodes, line)
	}
	realLineStop := max(opts.LineStart, opts.LineStart+len(lineNums)-1)
	highlightLines := code.HighlightSearchResultCode(opts.FilePath, language, lineNums, strings.Join(lineCodes, ""))

	escapeStatus := &charset.EscapeStatus{}
	lineEscapeStatus := make([]*charset.EscapeStatus, len(highlightLines))
	renderedSize := 0
	for i, hl := range highlightLines {
		status, formatted := charset.EscapeControlHTML(hl.FormattedContent, webCtx.Base.Locale, charset.EscapeOptionsForView())
		if renderedSize += len(formatted); renderedSize > maxCodePreviewOutputSize {
			return "", util.ErrorWrap(util.ErrContentTooLarge, "code preview is too large")
		}
		lineEscapeStatus[i], hl.FormattedContent = status, formatted
		escapeStatus.Combine(lineEscapeStatus[i])
	}

	return webCtx.RenderToHTML("base/markup_codepreview", map[string]any{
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
}
