// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markdown

import (
	"bytes"
	"html/template"
	"strings"

	"gitea.dev/modules/log"
	"gitea.dev/modules/markup"
	giteautil "gitea.dev/modules/util"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

const codeSuggestionAttribute = "gitea-code-suggestion"

// only the exact first info word counts, so "suggestion:-1+2" stays a plain fence
func isCodeSuggestionFence(fenced *ast.FencedCodeBlock, source []byte) bool {
	if fenced.Info == nil {
		return false
	}
	word, _, _ := bytes.Cut(fenced.Info.Segment.Value(source), []byte(" "))
	return bytes.EqualFold(word, []byte("suggestion"))
}

func codeSuggestionReplacement(fenced ast.Node, source []byte) string {
	replacement := string(fenced.Lines().Value(source))
	if replacement == "\n" { // clearing the prefilled code deletes the lines
		return ""
	}
	return replacement
}

func ParseCodeSuggestions(content string) (suggestions []string) {
	if !strings.Contains(strings.ToLower(content), "suggestion") {
		return nil
	}
	source := giteautil.NormalizeEOL([]byte(content))
	doc := goldmarkDefaultParser().Parse(text.NewReader(source))
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if fenced, ok := n.(*ast.FencedCodeBlock); ok && entering && isCodeSuggestionFence(fenced, source) {
			suggestions = append(suggestions, codeSuggestionReplacement(fenced, source))
		}
		return ast.WalkContinue, nil
	})
	return suggestions
}

func renderCodeSuggestion(ctx *markup.RenderContext, fenced *ast.FencedCodeBlock, source []byte) template.HTML {
	if ctx.RenderOptions.CodeSuggestion == nil || !isCodeSuggestionFence(fenced, source) {
		return ""
	}
	rendered, err := markup.DefaultRenderHelperFuncs.RenderCodeSuggestion(ctx, *ctx.RenderOptions.CodeSuggestion, codeSuggestionReplacement(fenced, source))
	if err != nil {
		log.Error("Unable to render code suggestion: %v", err)
	}
	return rendered
}
