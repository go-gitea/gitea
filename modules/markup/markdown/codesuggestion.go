// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markdown

import (
	"bytes"
	"context"
	"strings"

	"gitea.dev/modules/log"
	"gitea.dev/modules/markup"
	giteautil "gitea.dev/modules/util"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

const codeSuggestionAttribute = "gitea-code-suggestion"

var codeSuggestionsKey = parser.NewContextKey()

// only the exact first info word counts, so "suggestion:-1+2" stays a plain fence
func isCodeSuggestionFence(fenced *ast.FencedCodeBlock, source []byte) bool {
	if fenced.Info == nil {
		return false
	}
	for parent := fenced.Parent(); parent != nil; parent = parent.Parent() {
		if parent.Kind() == ast.KindBlockquote { // quoting a suggestion in a reply doesn't suggest it again
			return false
		}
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

// ParseCodeSuggestions returns the replacements of the fences that render shows as suggestions
func ParseCodeSuggestions(ctx context.Context, content string) []string {
	if !strings.Contains(strings.ToLower(content), "suggestion") {
		return nil
	}
	rctx := markup.NewRenderContext(ctx)
	sharedRender, release := acquireMarkdownRender(rctx)
	defer release()

	source, pc := prepareParse(rctx, giteautil.NormalizeEOL([]byte(content)))
	sharedRender.converter.Parser().Parse(text.NewReader(source), parser.WithContext(pc))
	suggestions, _ := pc.Get(codeSuggestionsKey).([]string)
	return suggestions
}

func transformCodeSuggestion(ctx *markup.RenderContext, pc parser.Context, fenced *ast.FencedCodeBlock, source []byte) {
	if !isCodeSuggestionFence(fenced, source) {
		return
	}
	replacement := codeSuggestionReplacement(fenced, source)
	suggestions, _ := pc.Get(codeSuggestionsKey).([]string)
	pc.Set(codeSuggestionsKey, append(suggestions, replacement))

	if ctx.RenderOptions.CodeSuggestion == nil {
		return
	}
	rendered, err := markup.DefaultRenderHelperFuncs.RenderCodeSuggestion(ctx, *ctx.RenderOptions.CodeSuggestion, replacement)
	if err != nil {
		log.Error("Unable to render code suggestion: %v", err)
	}
	if rendered != "" {
		fenced.SetAttributeString(codeSuggestionAttribute, rendered)
	}
}
