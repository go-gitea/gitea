// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package math

import (
	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/text"
)

// Inline struct represents inline math e.g. $...$ or \(...\)
type Inline struct {
	ast.BaseInline
	Value text.SingleLineValue
}

// Dump renders this inline math as debug
func (n *Inline) Dump(_source []byte) *ast.NodeDump {
	return ast.NewNodeDump(n, map[string]any{"Value": n.Value})
}

// KindInline is the kind for math inline
var KindInline = ast.NewNodeKind("MathInline")

// Kind returns KindInline
func (n *Inline) Kind() ast.NodeKind {
	return KindInline
}

// NewInline creates a new ast math inline node
func NewInline(value text.SingleLineValue) *Inline {
	n := &Inline{Value: value}
	n.Init(n)
	return n
}
