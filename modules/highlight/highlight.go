// Copyright 2015 The Gogs Authors. All rights reserved.
// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package highlight

import (
	"bytes"
	gohtml "html"
	"html/template"
	"iter"
	"strings"
	"sync"
	"time"

	"gitea.dev/modules/htmlutil"
	"gitea.dev/modules/log"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"

	"github.com/alecthomas/chroma/v3"
	chromahtml "github.com/alecthomas/chroma/v3/formatters/html"
	"github.com/alecthomas/chroma/v3/lexers"
	"github.com/alecthomas/chroma/v3/styles"
)

// don't highlight files larger than this many bytes for performance purposes
const sizeLimit = 1024 * 1024

type globalVarsType struct {
	highlightMapping map[string]string
	githubStyles     *chroma.Style
	htmlFormatter    *chromahtml.Formatter // shared because it caches the CSS built from the style
}

var (
	globalVarsMu  sync.Mutex
	globalVarsPtr *globalVarsType
)

func globalVars() *globalVarsType {
	// in the future, the globalVars might need to be re-initialized when settings change, so don't use sync.Once here
	globalVarsMu.Lock()
	defer globalVarsMu.Unlock()
	if globalVarsPtr == nil {
		globalVarsPtr = &globalVarsType{}
		globalVarsPtr.githubStyles = styles.Get("github")
		globalVarsPtr.highlightMapping = setting.GetHighlightMapping()
		globalVarsPtr.htmlFormatter = chromahtml.New(chromahtml.WithClasses(true),
			chromahtml.WithLineNumbers(false),
			chromahtml.PreventSurroundingPre(true),
		)
	}
	return globalVarsPtr
}

// UnsafeSplitHighlightedLines splits highlighted code into lines preserving HTML tags
// It always includes '\n', '\n' can appear at the end of each line or in the middle of HTML tags
// The '\n' is necessary for copying code from web UI to preserve original code lines
// ATTENTION: It uses the unsafe conversion between string and []byte for performance reason
// DO NOT make any modification to the returned [][]byte slice items
func UnsafeSplitHighlightedLines(code template.HTML) (ret [][]byte) {
	buf := util.UnsafeStringToBytes(string(code))
	lineCount := bytes.Count(buf, []byte("\n")) + 1
	ret = make([][]byte, 0, lineCount)
	nlTagClose := []byte("\n</")
	for {
		pos := bytes.IndexByte(buf, '\n')
		if pos == -1 {
			if len(buf) > 0 {
				ret = append(ret, buf)
			}
			return ret
		}
		// Chroma highlighting output sometimes have "</span>" right after \n, sometimes before.
		// * "<span>text\n</span>"
		// * "<span>text</span>\n"
		if bytes.HasPrefix(buf[pos:], nlTagClose) {
			pos1 := bytes.IndexByte(buf[pos:], '>')
			if pos1 != -1 {
				pos += pos1
			}
		}
		ret = append(ret, buf[:pos+1])
		buf = buf[pos+1:]
	}
}

func htmlEscape(code string) template.HTML {
	return template.HTML(gohtml.EscapeString(code))
}

func normalizeLexer(lexer chroma.Lexer) chroma.Lexer {
	if lexer != lexers.Fallback {
		lexer = chroma.Coalesce(lexer)
	}
	return lexer
}

// RenderCodeSlowGuess tries to get a lexer by file name and language first,
// if not found, it will try to guess the lexer by code content, which is slow (more than several hundreds of milliseconds).
func RenderCodeSlowGuess(fileName, language, code string) (output template.HTML, lexer chroma.Lexer, lexerDisplayName string) {
	// diff view newline will be passed as empty, change to literal '\n' so it can be copied
	// preserve literal newline in blame view
	if code == "" || code == "\n" {
		return "\n", nil, ""
	}

	if len(code) > sizeLimit {
		return htmlEscape(code), nil, ""
	}

	lexer = detectChromaLexerWithAnalyze(fileName, language, util.UnsafeStringToBytes(code)) // it is also slow
	lexer = normalizeLexer(lexer)
	return RenderCodeByLexer(lexer, code), lexer, formatLexerName(lexer.Config().Name)
}

// RenderCodeByLexer returns an HTML version of code string with chroma syntax highlighting classes
func RenderCodeByLexer(lexer chroma.Lexer, code string) template.HTML {
	if lexer == lexers.Fallback {
		return htmlEscape(code) // chroma is 3x slower for plain text
	}
	iterator, err := lexer.Tokenise(code)
	if err != nil {
		log.Error("Can't tokenize code: %v", err)
		return htmlEscape(code)
	}
	html, err := formatTokens(iterator)
	if err != nil {
		log.Error("Can't format code: %v", err)
		return htmlEscape(code)
	}
	return html
}

// RenderCodeLinesByLexer highlights the ascending zero-based lines with all preceding code as lexer context.
// It returns nil if the highlighting takes longer than the timeout, which is only checked between tokens.
func RenderCodeLinesByLexer(lexer chroma.Lexer, code string, lineNumbers []int, timeout time.Duration) map[int]template.HTML {
	iterator := chroma.Literator(chroma.Token{Type: chroma.Text, Value: code})
	if lexer != lexers.Fallback {
		var err error
		if iterator, err = lexer.Tokenise(code); err != nil {
			log.Error("Can't tokenize code: %v", err)
			return nil
		}
	}
	timedOut := false
	tokens, deadline := iterator, time.Now().Add(timeout)
	iterator = func(yield func(chroma.Token) bool) {
		for token := range tokens {
			if time.Now().After(deadline) {
				timedOut = true
				return
			}
			if !yield(token) {
				return
			}
		}
	}
	html, err := formatTokens(codeTokensForLines(iterator, lineNumbers))
	if err != nil {
		log.Error("Can't format code: %v", err)
		return nil
	}
	if timedOut {
		return nil
	}
	lines := make(map[int]template.HTML, len(lineNumbers))
	for idx, line := range UnsafeSplitHighlightedLines(html) {
		lines[lineNumbers[idx]] = template.HTML(util.UnsafeBytesToString(line))
	}
	return lines
}

func codeTokensForLines(tokens iter.Seq[chroma.Token], lineNumbers []int) iter.Seq[chroma.Token] {
	return func(yield func(chroma.Token) bool) {
		if len(lineNumbers) == 0 {
			return
		}
		line, target := 0, 0
		for pending := range tokens {
			for pending.Value != "" {
				token := pending
				nl := strings.IndexByte(token.Value, '\n')
				if nl >= 0 {
					token.Value = token.Value[:nl+1]
				}
				pending.Value = pending.Value[len(token.Value):]
				selected := line == lineNumbers[target]
				if nl >= 0 {
					line++
					if selected {
						target++
					}
				}
				if selected && !yield(token) {
					return
				}
				if target == len(lineNumbers) {
					return
				}
			}
		}
	}
}

func formatTokens(tokens iter.Seq[chroma.Token]) (template.HTML, error) {
	htmlBuf := &bytes.Buffer{}
	vars := globalVars()
	err := vars.htmlFormatter.Format(htmlBuf, vars.githubStyles, tokens) // the style is unused with classes
	return template.HTML(util.UnsafeBytesToString(htmlBuf.Bytes())), err
}

// RenderFullFile returns a slice of chroma syntax highlighted HTML lines of code and the matched lexer name
func RenderFullFile(fileName, language string, code []byte) ([]template.HTML, string) {
	if language == LanguagePlaintext || len(code) > sizeLimit {
		return renderPlainText(code), formatLexerName(LanguagePlaintext)
	}
	lexer := detectChromaLexerWithAnalyze(fileName, language, code)
	lexer = normalizeLexer(lexer)
	lexerName := formatLexerName(lexer.Config().Name)
	rendered := RenderCodeByLexer(lexer, util.UnsafeBytesToString(code))
	unsafeLines := UnsafeSplitHighlightedLines(rendered)
	lines := make([]template.HTML, len(unsafeLines))
	for idx, lineBytes := range unsafeLines {
		lines[idx] = template.HTML(util.UnsafeBytesToString(lineBytes))
	}
	return lines, lexerName
}

// renderPlainText returns non-highlighted HTML for code
func renderPlainText(code []byte) []template.HTML {
	lines := make([]template.HTML, 0, bytes.Count(code, []byte{'\n'})+1)
	pos := 0
	for pos < len(code) {
		var content []byte
		nextPos := bytes.IndexByte(code[pos:], '\n')
		if nextPos == -1 {
			content = code[pos:]
			pos = len(code)
		} else {
			content = code[pos : pos+nextPos+1]
			pos += nextPos + 1
		}
		lines = append(lines, htmlEscape(util.UnsafeBytesToString(content)))
	}
	return lines
}

func formatLexerName(name string) string {
	if name == LanguagePlaintext || name == chromaLexerFallback {
		return "Plaintext"
	}
	return util.ToTitleCaseNoLower(name)
}

func languageForCssAttrName(lang string) (forCSS, forAttr string) {
	s := strings.ToLower(lang)
	if s == "" || s == LanguagePlaintext || s == chromaLexerFallback {
		return "text", "text"
	}
	isValid := func(c byte) bool {
		// although "-" is valid in CSS name, it is used as a field separator, so we don't want to keep it in the name
		return 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '_'
	}
	idx := 0
	for ; idx < len(s); idx++ {
		if !isValid(s[idx]) {
			break
		}
	}
	if idx == len(s) {
		return s, lang
	}
	out := []byte(s)
	for i := idx; i < len(s); i++ {
		if !isValid(out[i]) {
			out[i] = '_'
		}
	}
	return string(out), lang
}

func CodeBlockAttributes(lang string) (preAttrs, codeAttrs template.HTML) {
	// Code block's "chroma" class is used to highlight the code.
	// "language-{LanguageName}" class is used as part of commonmark spec.
	// It's unclear about how to handle special chars for a language name like "Visual Basic.NET" or "C++" or "F#".
	// The commonmark spec seems wrong: https://spec.commonmark.org/0.31.2/#info-string, it just outputs invalid CSS class names.

	cssName, attrLang := languageForCssAttrName(lang)
	renderByFrontend := lang == "mermaid" || lang == "math"
	preExtraClasses := ""
	if renderByFrontend {
		preExtraClasses = " is-loading"
	}

	// The "math.ts" strictly depends on the structure: <pre class="code-block"><code class="language-math">...</code></pre>
	// * If "pre" exists, it is rendered as "block", otherwise, it is rendered as "inline"
	// The "mermaid.ts" also strictly depends on the structure: "pre" must exist because it is always rendered as "block".
	//
	// Hint: "data-code-language" is not exposed in some cases due to the Markup sanitizer, the rules can be refactored in the future if the attribute is useful.
	return htmlutil.HTMLFormat(`class="code-block%s"`, preExtraClasses), htmlutil.HTMLFormat(`class="chroma language-%s" data-code-language="%s"`, cssName, attrLang)
}
