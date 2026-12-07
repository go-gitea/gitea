// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markdown

import (
	"fmt"
	"io"

	"gitea.dev/modules/container"
	"gitea.dev/modules/highlight"
	"gitea.dev/modules/htmlutil"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/markup/internal"
	"gitea.dev/modules/markup/markdown/math"

	"github.com/yuin/goldmark/v2/ast"
	east "github.com/yuin/goldmark/v2/extension/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/renderer"
	"github.com/yuin/goldmark/v2/renderer/html"
	"github.com/yuin/goldmark/v2/text"
)

// ASTTransformer is a default transformer of the goldmark tree.
type ASTTransformer struct {
	internalVar    *internal.RenderVarMutable[internal.RenderInternal]
	attentionTypes container.Set[string]
}

func NewASTTransformer(internalVar *internal.RenderVarMutable[internal.RenderInternal]) *ASTTransformer {
	return &ASTTransformer{
		internalVar:    internalVar,
		attentionTypes: container.SetOf("note", "tip", "important", "warning", "caution"),
	}
}

func (g *ASTTransformer) applyElementDir(n ast.Node) {
	if !markup.RenderBehaviorForTesting.DisableAdditionalAttributes {
		n.SetAttribute("dir", attrValue("auto"))
	}
}

// Transform transforms the given AST tree.
func (g *ASTTransformer) Transform(node *ast.Document, reader text.Reader, pc parser.Context) {
	firstChild := node.FirstChild()
	ctx := pc.Get(renderContextKey).(*markup.RenderContext) //nolint:forcetypeassert // the renderer always seeds this key before parsing
	rc := pc.Get(renderConfigKey).(*RenderConfig)           //nolint:forcetypeassert // the renderer always seeds this key before parsing

	tocMode := ""
	if rc.yamlNode != nil {
		metaNode := rc.toMetaNode(g)
		if metaNode != nil {
			node.InsertBefore(firstChild, metaNode)
		}
		tocMode = rc.TOC
	}
	if ctx.RenderOptions.FeedExcerpt {
		filterFeedExcerpt(node)
	}

	_ = ast.Walk(node, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}

		switch v := n.(type) {
		case *ast.Paragraph:
			g.applyElementDir(v)
		case *ast.List:
			g.transformList(ctx, v, rc)
		case *ast.Text:
			if v.SoftLineBreak() && !v.HardLineBreak() {
				newLineHardBreak := ctx.RenderOptions.Metas["markdownNewLineHardBreak"] == "true"
				v.SetHardLineBreak(newLineHardBreak)
			}
		case *ast.Image:
			transformImageDescription(v, reader.Source())
			return ast.WalkSkipChildren, nil
		case *ast.CodeBlock:
			g.transformFencedCodeblock(v, reader)
		case *ast.Blockquote:
			return g.transformBlockquote(v, reader)
		}
		return ast.WalkContinue, nil
	})

	if ctx.RenderOptions.EnableHeadingIDGeneration {
		showTocInMain := tocMode == "true" /* old behavior, in main view */ || tocMode == "main"
		showTocInSidebar := !showTocInMain && tocMode != "false" // not hidden, not main, then show it in sidebar
		switch {
		case showTocInMain:
			ctx.TocShowInSection = markup.TocShowInMain
		case showTocInSidebar:
			ctx.TocShowInSection = markup.TocShowInSidebar
		}
	}

	if rc.Lang != "" {
		node.SetAttribute("lang", attrValue(rc.Lang))
	}
}

func transformImageDescription(parent ast.Node, source []byte) {
	for node := parent.FirstChild(); node != nil; {
		next := node.NextSibling()
		switch v := node.(type) {
		case *ast.CodeSpan:
			parent.ReplaceChild(node, ast.NewText(text.NewSingleLineValueFromString(v.Value.Value(source), text.IdentityDecoder)))
		case *math.Inline:
			parent.ReplaceChild(node, ast.NewText(v.Value))
		default:
			transformImageDescription(node, source)
		}
		node = next
	}
}

func filterFeedExcerpt(parent ast.Node) {
	for node := parent.FirstChild(); node != nil; {
		next := node.NextSibling()
		switch node.Kind() {
		case ast.KindText:
			if t, ok := node.(*ast.Text); ok && parent.Kind() == ast.KindLink && t.Value.IsEmpty() {
				parent.RemoveChild(node)
			}
		case ast.KindAutoLink, ast.KindCodeSpan, math.KindInline:
		case ast.KindParagraph, ast.KindHeading, ast.KindBlockquote, ast.KindList, ast.KindListItem,
			ast.KindEmphasis, ast.KindStrong, ast.KindLink,
			east.KindStrikethrough, east.KindDefinitionList, east.KindDefinitionTerm, east.KindDefinitionDescription:
			filterFeedExcerpt(node)
			if !node.HasChildren() {
				parent.RemoveChild(node)
			}
		default:
			parent.RemoveChild(node)
		}
		node = next
	}
}

// HTMLRenderer is an html.Extension that renders gitea specific features.
type HTMLRenderer struct {
	internalVar *internal.RenderVarMutable[internal.RenderInternal]
}

// NewHTMLRenderer creates a HTMLRenderer to render in the gitea form.
func NewHTMLRenderer(internalVar *internal.RenderVarMutable[internal.RenderInternal]) *HTMLRenderer {
	return &HTMLRenderer{internalVar: internalVar}
}

func (r *HTMLRenderer) RendererOptions(_config *html.Config) []html.Option {
	return []html.Option{
		html.WithNodeRendererDecorator(ast.KindCodeSpan, r.renderCodeSpan),
		html.WithNodeRenderers(map[ast.NodeKind]html.NodeRenderer{
			ast.KindDocument:  html.NodeRendererFunc(r.renderDocument),
			KindDetails:       html.NodeRendererFunc(r.renderDetails),
			KindSummary:       html.NodeRendererFunc(r.renderSummary),
			ast.KindCodeBlock: html.NodeRendererFunc(r.renderCodeBlock),
			KindAttention:     html.NodeRendererFunc(r.renderAttention),
			KindRawHTML:       html.NodeRendererFunc(r.renderRawHTML),
		}),
	}
}

func (r *HTMLRenderer) renderCodeBlock(w io.Writer, source []byte, node ast.Node, entering bool, _rc renderer.Context) (ast.WalkStatus, error) {
	if !entering {
		if _, err := io.WriteString(w, "</code></pre></div>"); err != nil {
			return ast.WalkStop, err
		}
		return ast.WalkContinue, nil
	}
	n, ok := node.(*ast.CodeBlock)
	if !ok {
		return ast.WalkStop, fmt.Errorf("renderCodeBlock: unexpected node %T", node)
	}
	language, _ := n.Language(source)
	preAttrs, codeAttrs := highlight.CodeBlockAttributes(language)
	if err := r.internalVar.Value.FormatWithSafeAttrsf(w, `<div class="code-block-container code-overflow-scroll"><pre %s><code %s>`, preAttrs, codeAttrs); err != nil {
		return ast.WalkStop, err
	}
	lexer := highlight.DetectChromaLexerByFileName("", language)
	if _, err := io.WriteString(w, string(highlight.RenderCodeByLexer(lexer, n.Value.Str(source)))); err != nil {
		return ast.WalkStop, err
	}
	return ast.WalkContinue, nil
}

func (r *HTMLRenderer) renderDocument(w io.Writer, source []byte, node ast.Node, entering bool, _rc renderer.Context) (ast.WalkStatus, error) {
	val, has := node.Attribute("lang")
	if !has {
		return ast.WalkContinue, nil
	}
	var err error
	if entering {
		_, err = io.WriteString(w, string(htmlutil.HTMLFormat(`<div lang="%s">`, val.Value(source))))
	} else {
		_, err = io.WriteString(w, "</div>")
	}
	if err != nil {
		return ast.WalkStop, err
	}
	return ast.WalkContinue, nil
}

func (r *HTMLRenderer) renderDetails(w io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	var err error
	if entering {
		if _, err = io.WriteString(w, "<details"); err != nil {
			return ast.WalkStop, err
		}
		html.RenderAttributes(w, source, node, nil, rc)
		_, err = io.WriteString(w, ">")
	} else {
		_, err = io.WriteString(w, "</details>")
	}

	if err != nil {
		return ast.WalkStop, err
	}

	return ast.WalkContinue, nil
}

func (r *HTMLRenderer) renderSummary(w io.Writer, _source []byte, _node ast.Node, entering bool, _rc renderer.Context) (ast.WalkStatus, error) {
	var err error
	if entering {
		_, err = io.WriteString(w, "<summary>")
	} else {
		_, err = io.WriteString(w, "</summary>")
	}

	if err != nil {
		return ast.WalkStop, err
	}

	return ast.WalkContinue, nil
}

func (r *HTMLRenderer) renderRawHTML(w io.Writer, _source []byte, node ast.Node, entering bool, _rc renderer.Context) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*RawHTML) //nolint:forcetypeassert // registered for KindRawHTML only
	_, err := io.WriteString(w, string(r.internalVar.Value.ProtectSafeAttrs(n.rawHTML)))
	if err != nil {
		return ast.WalkStop, err
	}
	return ast.WalkContinue, nil
}
