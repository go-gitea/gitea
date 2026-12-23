// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markdown

import (
	"bytes"
	"html/template"
	"strings"

	"gitea.dev/modules/charset"
	"gitea.dev/modules/highlight"
	"gitea.dev/modules/markup"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const codeSuggestionAttribute = "gitea-code-suggestion"

// only the exact first info word counts, so "suggestion:-1+2" stays a plain fence
func isCodeSuggestionFence(fenced *ast.FencedCodeBlock, source []byte) bool {
	if fenced.Info == nil {
		return false
	}
	word, _, _ := bytes.Cut(bytes.TrimSpace(fenced.Info.Segment.Value(source)), []byte(" "))
	word, _, _ = bytes.Cut(word, []byte("\t"))
	return bytes.EqualFold(word, []byte("suggestion"))
}

func codeSuggestionReplacement(fenced ast.Node, source []byte) string {
	replacement := strings.ReplaceAll(string(fenced.Lines().Value(source)), "\r\n", "\n")
	if replacement == "\n" { // clearing the prefilled code deletes the lines
		return ""
	}
	return replacement
}

// ParseCodeSuggestions returns the replacement text of every code suggestion block in the markdown content, in document order
func ParseCodeSuggestions(content string) (suggestions []string) {
	if !strings.Contains(strings.ToLower(content), "suggestion") {
		return nil
	}
	source := []byte(content)
	doc := goldmarkDefaultParser().Parse(text.NewReader(source))
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if fenced, ok := n.(*ast.FencedCodeBlock); ok && entering && isCodeSuggestionFence(fenced, source) {
			suggestions = append(suggestions, codeSuggestionReplacement(fenced, source))
		}
		return ast.WalkContinue, nil
	})
	return suggestions
}

func (r *HTMLRenderer) renderCodeSuggestion(w util.BufWriter, anchor markup.CodeSuggestionAnchor, suggestion markup.CodeSuggestionSource, replacement string) error {
	if err := r.internalVar.Value.FormatWithSafeAttrsf(w,
		`<div class="code-suggestion"><div class="code-suggestion-heading">%s</div><div class="code-suggestion-diff unicode-escaped"><div class="code-suggestion-lines chroma code-diff-unified">`,
		suggestion.Locale.Tr("repo.diff.suggestion.suggested_change")); err != nil {
		return err
	}
	lexer := highlight.DetectChromaLexerByFileName(anchor.FilePath, "")
	highlightLines := func(code string) (lines []template.HTML) {
		if code != "" {
			for _, line := range highlight.UnsafeSplitHighlightedLines(highlight.RenderCodeByLexer(lexer, code)) {
				lines = append(lines, template.HTML(line))
			}
		}
		return lines
	}
	deletions, additions := highlightLines(suggestion.Original), highlightLines(replacement)
	for lineIndex := range min(len(deletions), len(additions)) {
		deletions[lineIndex], additions[lineIndex] = suggestion.HighlightLinePair(deletions[lineIndex], additions[lineIndex])
	}
	for _, change := range []struct {
		class, marker string
		lines         []template.HTML
	}{{"del-code", "-", deletions}, {"add-code", "+", additions}} {
		for lineIndex, line := range change.lines {
			_, line = charset.EscapeControlHTML(line, suggestion.Locale)
			if err := r.internalVar.Value.FormatWithSafeAttrsf(w,
				`<div class="code-suggestion-row %s"><div class="code-suggestion-cell lines-num">%d</div><div class="code-suggestion-cell lines-type-marker">%s</div><div class="code-suggestion-cell lines-code"><code class="code-inner">%s</code></div></div>`,
				change.class, anchor.StartLine+uint64(lineIndex), change.marker, line); err != nil {
				return err
			}
		}
	}
	_, err := w.WriteString("</div></div></div>")
	return err
}
