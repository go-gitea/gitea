// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package math

import (
	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/text"
)

// Block represents a display math block e.g. $$...$$ or \[...\]
type Block struct {
	ast.BaseBlock
	Dollars bool
	Indent  int
	Closed  bool
	Inline  bool
	Value   text.Lines
}

// KindBlock is the node kind for math blocks
var KindBlock = ast.NewNodeKind("MathBlock")

// NewBlock creates a new math Block
func NewBlock(dollars bool, indent int) *Block {
	n := &Block{Dollars: dollars, Indent: indent}
	n.Init(n)
	return n
}

// Dump dumps the block to a string
func (n *Block) Dump(_source []byte) *ast.NodeDump {
	return ast.NewNodeDump(n, map[string]any{"Value": n.Value})
}

// Kind returns KindBlock for math Blocks
func (n *Block) Kind() ast.NodeKind {
	return KindBlock
}
