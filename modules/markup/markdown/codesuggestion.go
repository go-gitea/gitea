// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markdown

import (
	"bytes"

	"gitea.dev/modules/log"
	"gitea.dev/modules/markup"

	"github.com/yuin/goldmark/ast"
)

const codeSuggestionAttribute = "gitea-code-suggestion"

func transformCodeSuggestion(ctx *markup.RenderContext, fenced *ast.FencedCodeBlock, source []byte) {
	if fenced.Info == nil {
		return
	}
	word, _, _ := bytes.Cut(fenced.Info.Segment.Value(source), []byte(" "))
	if !bytes.EqualFold(word, []byte("suggestion")) { // "suggestion:-1+2" stays a plain fence
		return
	}
	replacement := string(fenced.Lines().Value(source))
	if replacement == "\n" { // clearing the prefilled code deletes the lines
		replacement = ""
	}
	ctx.CodeSuggestions = append(ctx.CodeSuggestions, replacement)
	if ctx.RenderOptions.CodeSuggestion == nil {
		return
	}
	rendered, err := markup.DefaultRenderHelperFuncs.RenderCodeSuggestion(ctx, *ctx.RenderOptions.CodeSuggestion, len(ctx.CodeSuggestions)-1, replacement)
	if err != nil {
		log.Error("Unable to render code suggestion: %v", err)
	}
	if rendered != "" {
		fenced.SetAttributeString(codeSuggestionAttribute, rendered)
	}
}
