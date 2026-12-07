// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package math

import (
	"html/template"
	"io"

	giteaUtil "gitea.dev/modules/util"

	gast "github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/renderer"
	"github.com/yuin/goldmark/v2/renderer/html"
)

// Block render output:
// 	<pre class="code-block is-loading"><code class="language-math">...</code></pre>
//
// Keep in mind that there is another "code block" render in "func (r *HTMLRenderer) renderCodeBlock"
// "renderCodeBlock" outputs the math block with extra "chroma" class:
// 	<pre class="code-block is-loading"><code class="chroma language-math">...</code></pre>
//
// Special classes:
// * "is-loading": show a loading indicator
// * "display": used by JS to decide to render as a block, otherwise render as inline

func (e *Extension) renderBlock(w io.Writer, source []byte, node gast.Node, entering bool, rc renderer.Context) (gast.WalkStatus, error) {
	n := node.(*Block) //nolint:forcetypeassert // registered for KindBlock only
	if entering {
		codeHTML := giteaUtil.Iif[template.HTML](n.Inline, "", `<pre class="code-block is-loading">`) + `<code class="language-math">`
		_, _ = io.WriteString(w, string(e.internalVar.Value.ProtectSafeAttrs(codeHTML)))
		_, _ = n.Value.WriteTo(html.ContextTextWriter(rc), source)
	} else {
		_, _ = io.WriteString(w, `</code>`+giteaUtil.Iif(n.Inline, "", `</pre>`)+"\n")
	}
	return gast.WalkContinue, nil
}
