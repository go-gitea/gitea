// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package math

import (
	"fmt"
	"io"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/renderer"
	"github.com/yuin/goldmark/v2/renderer/html"
)

// Inline render output:
// <code class="language-math">...</code>

func (e *Extension) renderInline(w io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	if !entering {
		_, _ = io.WriteString(w, `</code>`)
		return ast.WalkContinue, nil
	}
	n, ok := node.(*Inline)
	if !ok {
		return ast.WalkStop, fmt.Errorf("renderInline: unexpected node %T", node)
	}
	_, _ = io.WriteString(w, string(e.internalVar.Value.ProtectSafeAttrs(`<code class="language-math">`)))
	_, _ = n.Value.WriteTo(html.ContextTextWriter(rc), source)
	return ast.WalkSkipChildren, nil
}
