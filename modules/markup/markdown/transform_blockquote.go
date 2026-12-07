// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markdown

import (
	"io"
	"strings"

	"gitea.dev/modules/svg"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/renderer"
	"github.com/yuin/goldmark/v2/text"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// renderAttention renders a quote marked with i.e. "> **Note**" or "> [!Warning]" with a corresponding svg
func (r *HTMLRenderer) renderAttention(w io.Writer, _source []byte, node ast.Node, entering bool, _rc renderer.Context) (ast.WalkStatus, error) {
	if entering {
		n := node.(*Attention) //nolint:forcetypeassert // registered for KindAttention only
		var octiconName string
		switch n.AttentionType {
		case "tip":
			octiconName = "light-bulb"
		case "important":
			octiconName = "report"
		case "warning":
			octiconName = "alert"
		case "caution":
			octiconName = "stop"
		default: // including "note"
			octiconName = "info"
		}
		svgHTML := svg.RenderHTML("octicon-"+octiconName, 16, "attention-icon attention-"+n.AttentionType)
		_, _ = io.WriteString(w, string(r.internalVar.Value.ProtectSafeAttrs(svgHTML)))
	}
	return ast.WalkContinue, nil
}

func (g *ASTTransformer) blockquoteAttention(paragraph ast.Node, source []byte) (string, []ast.Node) {
	first := paragraph.FirstChild()
	if first == nil {
		return "", nil
	}
	switch first.Kind() {
	case ast.KindEmphasis, ast.KindStrong:
		name, _ := childSingleText(first, source)
		if name = strings.ToLower(name); g.attentionTypes.Contains(name) {
			return name, []ast.Node{first}
		}
	default:
		var nodes []ast.Node
		var marker strings.Builder
		for node := first; node != nil && len(nodes) < 3; node = node.NextSibling() {
			part, ok := node.(*ast.Text)
			if !ok {
				break
			}
			nodes = append(nodes, node)
			marker.WriteString(part.Value.Str(source))
			if node.NextSibling() != nil && !part.SoftLineBreak() && !part.HardLineBreak() {
				continue
			}
			name, ok := strings.CutPrefix(marker.String(), "[!")
			if ok {
				name, ok = strings.CutSuffix(name, "]")
			} else if name, ok = strings.CutPrefix(marker.String(), `\[!`); ok {
				name, ok = strings.CutSuffix(name, `\]`)
			}
			if name = strings.ToLower(name); ok && g.attentionTypes.Contains(name) {
				return name, nodes
			}
			break
		}
	}
	return "", nil
}

func (g *ASTTransformer) transformBlockquote(v *ast.Blockquote, reader text.Reader) (ast.WalkStatus, error) {
	firstParagraph := v.FirstChild()
	if firstParagraph == nil {
		return ast.WalkContinue, nil
	}
	g.applyElementDir(firstParagraph)

	attentionType, processedNodes := g.blockquoteAttention(firstParagraph, reader.Source())
	if attentionType == "" {
		return ast.WalkContinue, nil
	}

	// color the blockquote
	v.SetAttribute(g.internalVar.Value.SafeAttr("class"), attrValue(g.internalVar.Value.SafeValue("attention-header attention-"+attentionType)))

	strong := ast.NewStrong()
	strong.SetAttribute(g.internalVar.Value.SafeAttr("class"), attrValue(g.internalVar.Value.SafeValue("attention-"+attentionType)))
	// replace the ![TYPE] with a dedicated paragraph of icon+Type
	attentionParagraph := ast.N(ast.NewParagraph(), NewAttention(attentionType), ast.N(strong, cases.Title(language.English).String(attentionType)))
	g.applyElementDir(attentionParagraph)
	firstParagraph.Parent().InsertBefore(firstParagraph, attentionParagraph)
	for _, processed := range processedNodes {
		firstParagraph.RemoveChild(processed)
	}
	if firstParagraph.ChildCount() == 0 {
		firstParagraph.Parent().RemoveChild(firstParagraph)
	}
	return ast.WalkContinue, nil
}
