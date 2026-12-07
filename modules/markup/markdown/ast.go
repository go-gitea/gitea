// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markdown

import (
	"html/template"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/text"
)

// Details is a block that contains Summary and details
type Details struct {
	ast.BaseBlock
}

// Dump implements Node.Dump .
func (n *Details) Dump(_source []byte) *ast.NodeDump {
	return ast.NewNodeDump(n, nil)
}

// KindDetails is the NodeKind for Details
var KindDetails = ast.NewNodeKind("Details")

// Kind implements Node.Kind.
func (n *Details) Kind() ast.NodeKind {
	return KindDetails
}

// NewDetails returns a new Paragraph node.
func NewDetails() *Details {
	n := &Details{}
	n.Init(n)
	return n
}

// Summary is a block that contains the summary of details block
type Summary struct {
	ast.BaseBlock
}

// Dump implements Node.Dump .
func (n *Summary) Dump(_source []byte) *ast.NodeDump {
	return ast.NewNodeDump(n, nil)
}

// KindSummary is the NodeKind for Summary
var KindSummary = ast.NewNodeKind("Summary")

// Kind implements Node.Kind.
func (n *Summary) Kind() ast.NodeKind {
	return KindSummary
}

// NewSummary returns a new Summary node.
func NewSummary() *Summary {
	n := &Summary{}
	n.Init(n)
	return n
}

// Icon is an inline for a Fomantic UI icon
type Icon struct {
	ast.BaseInline
	Name []byte
}

// Attention is an inline for an attention
type Attention struct {
	ast.BaseInline
	AttentionType string
}

// Dump implements Node.Dump.
func (n *Attention) Dump(_source []byte) *ast.NodeDump {
	return ast.NewNodeDump(n, map[string]any{"AttentionType": n.AttentionType})
}

// KindAttention is the NodeKind for Attention
var KindAttention = ast.NewNodeKind("Attention")

// Kind implements Node.Kind.
func (n *Attention) Kind() ast.NodeKind {
	return KindAttention
}

// NewAttention returns a new Attention node.
func NewAttention(attentionType string) *Attention {
	n := &Attention{AttentionType: attentionType}
	n.Init(n)
	return n
}

var KindRawHTML = ast.NewNodeKind("RawHTML")

type RawHTML struct {
	ast.BaseBlock
	rawHTML template.HTML
}

func (n *RawHTML) Dump(_source []byte) *ast.NodeDump {
	return ast.NewNodeDump(n, map[string]any{"RawHTML": string(n.rawHTML)})
}

func (n *RawHTML) Kind() ast.NodeKind {
	return KindRawHTML
}

func NewRawHTML(rawHTML template.HTML) *RawHTML {
	n := &RawHTML{rawHTML: rawHTML}
	n.Init(n)
	return n
}

func attrValue(value string) text.MultiLineValue {
	return text.NewMultiLineValueFromString(value, text.IdentityDecoder)
}

func childSingleText(node ast.Node, source []byte) (string, bool) {
	if node.FirstChild() == nil || node.FirstChild() != node.LastChild() {
		return "", false
	}
	c, ok := node.FirstChild().(*ast.Text)
	if !ok {
		return "", false
	}
	return c.Value.Str(source), true
}
