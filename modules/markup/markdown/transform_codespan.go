// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markdown

import (
	"io"
	"strings"

	"github.com/microcosm-cc/bluemonday/css"
	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/renderer"
	"github.com/yuin/goldmark/v2/renderer/html"
)

func (r *HTMLRenderer) renderCodeSpan(next html.NodeRenderer) html.NodeRenderer {
	return html.NodeRendererFunc(func(w io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
		if span, ok := node.(*ast.CodeSpan); !entering && ok {
			if color := span.Value.Value(source); cssColorHandler(color) && len(span.Value.Indices()) == 1 {
				if err := r.internalVar.Value.FormatWithSafeAttrsf(w, `<span class="color-preview" style="background-color: %s"></span>`, color); err != nil {
					return ast.WalkStop, err
				}
			}
		}
		return next.Render(w, source, node, entering, rc)
	})
}

// cssColorHandler checks if a string is a render-able CSS color value.
// The code is from "github.com/microcosm-cc/bluemonday/css.ColorHandler", except that it doesn't handle color words like "red".
func cssColorHandler(value string) bool {
	value = strings.ToLower(value)
	if css.HexRGB.MatchString(value) {
		return true
	}
	if css.RGB.MatchString(value) {
		return true
	}
	if css.RGBA.MatchString(value) {
		return true
	}
	if css.HSL.MatchString(value) {
		return true
	}
	return css.HSLA.MatchString(value)
}
