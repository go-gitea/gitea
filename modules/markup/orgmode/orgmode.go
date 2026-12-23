// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package orgmode

import (
	"fmt"
	"html/template"
	"io"
	"strings"

	"gitea.dev/modules/highlight"
	"gitea.dev/modules/htmlutil"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/panicx"
	"gitea.dev/modules/setting"

	"gitea.com/gitea/go-org/v2/org"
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

// Render renders org-mode raw bytes to HTML
func Render(ctx *markup.RenderContext, input io.Reader, output io.Writer) (err error) {
	defer func() {
		if recovered := panicx.GuardRecovered(recover(), "panic in orgmode render"); recovered != nil {
			err = recovered
		}
	}()

	w := &orgWriter{rctx: ctx, HTMLWriter: org.NewHTMLWriter()}
	w.ExtendingWriter = w
	w.HighlightCodeBlock = func(source, lang string, _ bool, _ map[string]string) string {
		preAttrs, _ := highlight.CodeBlockAttributes(lang)
		sb := &strings.Builder{}
		_ = ctx.RenderInternal.FormatWithSafeAttrsf(sb, `<pre %s>`, preAttrs)
		_, _ = sb.WriteString(w.renderCode(source, lang))
		_, _ = sb.WriteString("</pre>")
		return sb.String()
	}

	// don't load other files for "#+INCLUDE" and "#+SETUPFILE", see also WriteInclude
	doc, err := org.ParseRead(input, org.WithReadFile(nil))
	if err != nil {
		return fmt.Errorf("orgmode.Render failed: %w", err)
	}
	res, err := org.Write(doc, w)
	if err != nil {
		return fmt.Errorf("orgmode.Render failed: %w", err)
	}
	_, err = io.WriteString(output, res)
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

type orgWriter struct {
	*org.HTMLWriter
	rctx *markup.RenderContext
}

var _ org.Writer = (*orgWriter)(nil)

// renderCode returns the highlighted code in a "code" element
func (r *orgWriter) renderCode(source, lang string) string {
	defer panicx.Guard("panic in orgmode renderCode")
	_, codeAttrs := highlight.CodeBlockAttributes(lang)
	lexer := highlight.DetectChromaLexerByFileName("", lang) // don't use content to detect, it is too slow
	sb := &strings.Builder{}
	_ = r.rctx.RenderInternal.FormatWithSafeAttrsf(sb, `<code %s>`, codeAttrs)
	_, _ = sb.WriteString(string(highlight.RenderCodeByLexer(lexer, source)))
	_, _ = sb.WriteString("</code>")
	return sb.String()
}

// WriteInlineBlock renders "src_lang{code}" like an inline code of markdown
func (r *orgWriter) WriteInlineBlock(b org.InlineBlock) {
	if b.Name != "src" {
		r.HTMLWriter.WriteInlineBlock(b)
		return
	}
	_, _ = r.WriteString(r.renderCode(org.String(b.Children...), strings.ToLower(b.Parameters[0])))
}

// WriteInclude leaves the plain text to end users, because other files are not loaded
func (r *orgWriter) WriteInclude(i org.Include) {
	_, _ = r.WriteString(r.HighlightCodeBlock("#+INCLUDE: "+i.Value, "text", false, nil) + "\n")
}

func (r *orgWriter) resolveLink(link string) string {
	return strings.TrimPrefix(link, "file:")
}

// WriteRegularLink renders images, links or videos
func (r *orgWriter) WriteRegularLink(l org.RegularLink) {
	if strings.HasPrefix(l.URL, "*") {
		r.HTMLWriter.WriteRegularLink(l) // "[[*Headline]]", only HTMLWriter knows the ID of the headline
		return
	}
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
