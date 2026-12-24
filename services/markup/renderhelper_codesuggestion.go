// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"cmp"
	"context"
	"errors"
	"html/template"
	"strings"

	"gitea.dev/models/unit"
	"gitea.dev/modules/cache"
	"gitea.dev/modules/charset"
	"gitea.dev/modules/git"
	"gitea.dev/modules/highlight"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
	gitea_context "gitea.dev/services/context"
	"gitea.dev/services/gitdiff"
)

const maxCodeSuggestionLines = 1000

var maxCodeSuggestionOutputSize = maxCodePreviewsPerRequest * maxCodePreviewOutputSize // per request

type codeSuggestionOutputSizeKey struct{}

func renderCodeSuggestion(ctx context.Context, anchor markup.CodeSuggestionAnchor, replacement string) (template.HTML, error) {
	webCtx := gitea_context.GetWebContext(ctx)
	if webCtx == nil || webCtx.Repo == nil || !webCtx.Repo.Permission.CanRead(unit.TypeCode) {
		return "", nil
	}
	outputSize, _ := webCtx.GetContextValue(codeSuggestionOutputSizeKey{}).(int)
	if outputSize >= maxCodeSuggestionOutputSize {
		return "", nil
	}
	original, err := ReadCodeSuggestionOriginal(ctx, webCtx.Repo.GitRepo, anchor)
	if errors.Is(err, util.ErrNotExist) || len(original) > maxCodePreviewSize || anchor.EndLine-anchor.StartLine >= maxCodeSuggestionLines {
		return "", nil
	} else if err != nil {
		return "", err
	}

	lexer := highlight.DetectChromaLexerByFileName(anchor.FilePath, "")
	highlightLines := func(code string) (lines []template.HTML) {
		if code == "" {
			return nil
		}
		for _, line := range highlight.UnsafeSplitHighlightedLines(highlight.RenderCodeByLexer(lexer, code)) {
			lines = append(lines, template.HTML(line))
		}
		return lines
	}
	deletions, additions := highlightLines(original+"\n"), highlightLines(replacement)
	for index := range min(len(deletions), len(additions)) {
		deletions[index], additions[index] = gitdiff.HighlightDiffLinePair(deletions[index], additions[index])
	}

	type row struct {
		Class, Marker string
		Line          uint64
		Content       template.HTML
	}
	rows := make([]row, 0, len(deletions)+len(additions))
	addRows := func(class, marker string, lines []template.HTML) {
		for index, line := range lines {
			_, content := charset.EscapeControlHTML(line, webCtx.Locale)
			rows = append(rows, row{class, marker, anchor.StartLine + uint64(index), content})
		}
	}
	addRows("del-code", "-", deletions)
	addRows("add-code", "+", additions)
	rendered, err := webCtx.RenderToHTML("base/markup_codesuggestion", map[string]any{"Rows": rows})
	webCtx.SetContextValue(codeSuggestionOutputSizeKey{}, outputSize+len(rendered))
	return rendered, err
}

func ReadCodeSuggestionOriginal(ctx context.Context, repo *git.Repository, anchor markup.CodeSuggestionAnchor) (string, error) {
	if anchor.StartLine == 0 || anchor.StartLine > anchor.EndLine || !git.IsStringValidObjectID(nil, anchor.CommitID) {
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
		if err != nil || int64(len(content)) > setting.UI.MaxDisplayFileSize {
			return nil, cmp.Or[error](err, util.ErrNotExist)
		}
		content = strings.TrimPrefix(content, "\ufeff") // belongs to the file, not to its first line
		return strings.Split(strings.TrimSuffix(strings.ReplaceAll(content, "\r\n", "\n"), "\n"), "\n"), nil
	})
	if err != nil || anchor.EndLine > uint64(len(lines)) {
		return "", cmp.Or[error](err, util.ErrNotExist)
	}
	return strings.Join(lines[anchor.StartLine-1:anchor.EndLine], "\n"), nil
}
