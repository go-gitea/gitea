// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package orgmode

import (
	"bytes"
	"fmt"
	"html/template"
	"io"
	"regexp"
	"strings"

	"gitea.dev/modules/highlight"
	"gitea.dev/modules/htmlutil"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"

	"github.com/niklasfasching/go-org/org"
)

func init() {
	markup.RegisterRenderer(renderer{})
}

// Renderer implements markup.Renderer for orgmode
type renderer struct{}

var (
	_ markup.Renderer            = (*renderer)(nil)
	_ markup.PostProcessRenderer = (*renderer)(nil)
)

func (renderer) Name() string {
	return "orgmode"
}

func (renderer) NeedPostProcess() bool { return true }

func (renderer) FileNamePatterns() []string {
	return []string{"*.org"}
}

func (renderer) SanitizerRules() []setting.MarkupSanitizerRule {
	return []setting.MarkupSanitizerRule{}
}

// go-org parses nested blocks and chained "#+NAME:" or "#+RESULTS:" lines recursively without a limit,
// a stack overflow is fatal for the whole process, so too deeply nested content is not parsed at all
const maxNestingDepth = 100

var (
	nestingRegexp = regexp.MustCompile(`(?i)#\+(begin|end)_(\w+)|#\+(name|results):`)
	// headlines, footnote definitions, drawers and affiliated keywords keep parsing the following lines as their children,
	// so a "#+RESULTS:" line among them still nests deeper and they must not end a chain
	nestingContainerRegexp = regexp.MustCompile(`(?i)^(\*+\s|\[fn:[\w-]+\]|\s*:\S+:\s*$|\s*#\+(caption|attr_html):)`)
)

// exceedsNestingDepth over-approximates the parser's recursion depth, it also matches inside raw blocks and "#+TITLE:" values which go-org parses again
func exceedsNestingDepth(content []byte) bool {
	type level struct {
		name   string
		weight int
	}
	var stack []level
	depth, chain := 0, 0
	for line := range bytes.Lines(content) {
		m := nestingRegexp.FindSubmatch(line)
		switch {
		case m == nil:
			if !nestingContainerRegexp.Match(line) {
				chain = 0
			}
		case len(m[3]) > 0:
			chain++
		case strings.EqualFold(string(m[1]), "begin"):
			stack = append(stack, level{strings.ToUpper(string(m[2])), chain + 1})
			depth, chain = depth+chain+1, 0
		default:
			if len(stack) > 0 && stack[len(stack)-1].name == strings.ToUpper(string(m[2])) {
				depth -= stack[len(stack)-1].weight
				stack = stack[:len(stack)-1]
			}
			chain = 0
		}
		if depth+chain > maxNestingDepth {
			return true
		}
	}
	return false
}

// Render renders orgmode raw bytes to HTML
func Render(ctx *markup.RenderContext, input io.Reader, output io.Writer) error {
	buf, err := io.ReadAll(input)
	if err != nil {
		return err
	}
	if exceedsNestingDepth(buf) {
		_, err = htmlutil.HTMLPrintf(output, "<pre>%s</pre>", util.UnsafeBytesToString(buf))
		return err
	}

	htmlWriter := org.NewHTMLWriter()
	htmlWriter.HighlightCodeBlock = func(source, lang string, inline bool, params map[string]string) string {
		defer func() {
			if err := recover(); err != nil {
				// catch the panic, log the error and return empty result
				log.Error("Panic in HighlightCodeBlock: %v\n%s", err, log.Stack(2))
			}
		}()

		preAttrs, codeAttrs := highlight.CodeBlockAttributes(lang)
		lexer := highlight.DetectChromaLexerByFileName("", lang) // don't use content to detect, it is too slow
		sb := &strings.Builder{}
		_ = ctx.RenderInternal.FormatWithSafeAttrsf(sb, `<pre %s><code %s>`, preAttrs, codeAttrs)
		_, _ = sb.WriteString(string(highlight.RenderCodeByLexer(lexer, source)))
		_, _ = sb.WriteString("</code></pre>")
		return sb.String()
	}

	w := &orgWriter{rctx: ctx, HTMLWriter: htmlWriter, macroBudget: maxMacroExpansionSize}
	htmlWriter.ExtendingWriter = w

	cfg := org.New()
	cfg.ReadFile = func(path string) ([]byte, error) {
		// actually the orgmode render doesn't support rendering the content from the content again,
		// so just leave the plain text to end users
		content := fmt.Sprintf("#+INCLUDE: [[%s]]", path)
		return []byte(content), nil
	}
	doc := cfg.Silent().Parse(bytes.NewReader(buf), "")
	w.doc = doc
	res, err := doc.Write(w)
	if err != nil {
		return fmt.Errorf("orgmode.Render failed: %w", err)
	}
	_, err = io.Copy(output, strings.NewReader(res))
	return err
}

// RenderString renders orgmode string to HTML string
func RenderString(ctx *markup.RenderContext, content string) (string, error) {
	var buf strings.Builder
	if err := Render(ctx, strings.NewReader(content), &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// Render renders orgmode string to HTML string
func (renderer) Render(ctx *markup.RenderContext, input io.Reader, output io.Writer) error {
	return Render(ctx, input, output)
}

const (
	maxMacroDepth         = 10
	maxMacroExpansionSize = 1024 * 1024
)

type orgWriter struct {
	*org.HTMLWriter
	rctx *markup.RenderContext
	doc  *org.Document

	macroDepth  int
	macroBudget int // remaining bytes all macro expansions may produce
}

var _ org.Writer = (*orgWriter)(nil)

// WriteMacro is go-org's HTMLWriter.WriteMacro with limits, it recurses forever on self-referential macros and grows exponentially on nested ones
func (r *orgWriter) WriteMacro(m org.Macro) {
	macro := r.doc.Macros[m.Name]
	if macro == "" || r.macroDepth >= maxMacroDepth {
		return
	}
	for i, param := range m.Parameters {
		placeholder := fmt.Sprintf("$%d", i+1)
		if len(macro)+strings.Count(macro, placeholder)*(len(param)-len(placeholder)) > r.macroBudget {
			return
		}
		macro = strings.ReplaceAll(macro, placeholder, param)
	}
	if len(macro) > r.macroBudget {
		return
	}
	r.macroBudget -= len(macro)
	r.macroDepth++
	defer func() { r.macroDepth-- }()
	org.WriteNodes(r, r.doc.Parse(strings.NewReader(macro), r.doc.Path).Nodes...)
}

func (r *orgWriter) resolveLink(link string) string {
	return strings.TrimPrefix(link, "file:")
}

// WriteRegularLink renders images, links or videos
func (r *orgWriter) WriteRegularLink(l org.RegularLink) {
	link := r.resolveLink(l.URL)
	// Inspired by https://github.com/niklasfasching/go-org/blob/6eb20dbda93cb88c3503f7508dc78cbbc639378f/org/html_writer.go#L406-L427
	switch l.Kind() {
	case "image":
		if l.Description == nil {
			_, _ = htmlutil.HTMLPrintf(r, `<img src="%s" alt="%s">`, link, link)
		} else {
			imageSrc := r.resolveLink(org.String(l.Description...))
			_, _ = htmlutil.HTMLPrintf(r, `<a href="%s"><img src="%s" alt="%s"></a>`, link, imageSrc, imageSrc)
		}
	case "video":
		if l.Description == nil {
			_, _ = htmlutil.HTMLPrintf(r, `<video src="%s">%s</video>`, link, link)
		} else {
			videoSrc := r.resolveLink(org.String(l.Description...))
			_, _ = htmlutil.HTMLPrintf(r, `<a href="%s"><video src="%s">%s</video></a>`, link, videoSrc, videoSrc)
		}
	default:
		var description any = link
		if l.Description != nil {
			description = template.HTML(r.WriteNodesAsString(l.Description...)) // orgmode HTMLWriter outputs HTML content
		}
		_, _ = htmlutil.HTMLPrintf(r, `<a href="%s">%s</a>`, link, description)
	}
}
