// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markdown

import (
	"bytes"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/text"
)

func (g *ASTTransformer) transformFencedCodeblock(v *ast.CodeBlock, reader text.Reader) {
	// * Some engines support a meta syntax for appending the filename after the language, separated by a colon
	//   * https://www.glukhov.org/documentation-tools/markdown/markdown-codeblocks/
	// * Some engines support additional "options" after the language, separated by a space or comma: ```rust,ignore```
	//   * https://docs.readme.com/rdmd/docs/code-blocks
	//   * https://next-book.vercel.app/reference/fencedcode
	if v.Info.IsOwned() {
		return
	}
	if newEnd := bytes.IndexAny(v.Info.Bytes(reader.Source()), " ,:"); newEnd != -1 {
		v.Info = v.Info.WithStop(v.Info.Index().Start + newEnd)
	}
}
