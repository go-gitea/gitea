// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"html/template"
	"io"
	"strings"

	"gitea.dev/models/perm/access"
	"gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/charset"
	"gitea.dev/modules/git"
	"gitea.dev/modules/git/languagestats"
	"gitea.dev/modules/indexer/code"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	gitea_context "gitea.dev/services/context"
	"gitea.dev/services/gitdiff"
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

	dbRepo, err := repo.GetRepositoryByOwnerAndName(ctx, opts.OwnerName, opts.RepoName)
	if err != nil {
		return "", err
	}

	perms, err := access.GetDoerRepoPermission(ctx, dbRepo, webCtx.Doer)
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
	language, _ := languagestats.GetFileLanguage(ctx, gitRepo, opts.CommitID, opts.FilePath)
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

func getCodeSuggestionSource(ctx context.Context, anchor markup.CodeSuggestionAnchor) (markup.CodeSuggestionSource, error) {
	webCtx := gitea_context.GetWebContext(ctx)
	if webCtx == nil || webCtx.Repo == nil || !webCtx.Repo.Permission.CanRead(unit.TypeCode) {
		return markup.CodeSuggestionSource{}, util.ErrNotExist
	}
	original, err := ReadCodeSuggestionOriginal(ctx, webCtx.Repo.GitRepo, anchor)
	if err != nil || len(original) > maxCodePreviewSize {
		return markup.CodeSuggestionSource{}, cmp.Or[error](err, util.ErrNotExist)
	}
	return markup.CodeSuggestionSource{
		Locale:            webCtx.Locale,
		Original:          original + "\n",
		HighlightLinePair: gitdiff.HighlightDiffLinePair,
	}, nil
}

func CodeSuggestionAnchorFromForm(ctx *gitea_context.Base) markup.CodeSuggestionAnchor {
	line := uint64(ctx.FormInt64("line"))
	return markup.CodeSuggestionAnchor{
		CommitID:  ctx.FormString("commit_id"),
		FilePath:  ctx.FormString("path"),
		StartLine: cmp.Or(uint64(ctx.FormInt64("start_line")), line),
		EndLine:   line,
	}
}

func ReadCodeSuggestionOriginal(ctx context.Context, repo *git.Repository, anchor markup.CodeSuggestionAnchor) (string, error) {
	if repo == nil || anchor.StartLine == 0 || anchor.StartLine > anchor.EndLine {
		return "", util.ErrNotExist
	}
	objectFormat, err := repo.GetObjectFormat(ctx)
	if err != nil {
		return "", err
	}
	if !git.IsStringValidObjectID(objectFormat, anchor.CommitID) {
		return "", util.ErrNotExist
	}
	type fileKey struct {
		repo               *git.Repository
		commitID, filePath string
	}
	lines, err := cache.GetWithContextCache(ctx, "codeSuggestionFileLines", fileKey{repo, anchor.CommitID, anchor.FilePath}, func(ctx context.Context, key fileKey) ([]string, error) {
		commit, err := key.repo.GetCommit(ctx, key.commitID)
		if err != nil {
			return nil, err
		}
		blob, err := commit.GetBlobByPath(ctx, key.repo, key.filePath)
		if err != nil {
			return nil, err
		}
		content, err := blob.GetBlobContent(ctx, setting.UI.MaxDisplayFileSize+1)
		if err != nil || content == "" || int64(len(content)) > setting.UI.MaxDisplayFileSize || strings.ContainsRune(content, 0) {
			return nil, cmp.Or[error](err, util.ErrNotExist)
		}
		return strings.Split(strings.TrimSuffix(strings.ReplaceAll(content, "\r\n", "\n"), "\n"), "\n"), nil
	})
	if err != nil || anchor.EndLine > uint64(len(lines)) {
		return "", cmp.Or[error](err, util.ErrNotExist)
	}
	return strings.Join(lines[anchor.StartLine-1:anchor.EndLine], "\n"), nil
}
