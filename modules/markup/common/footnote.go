// Copyright 2019 Yusuke Inuzuka
// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

// Most of what follows is a subtly changed version of github.com/yuin/goldmark/extension/footnote.go

package common

import (
	"bytes"
	"fmt"
	"io"
	"strconv"
	"unicode"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/renderer"
	"github.com/yuin/goldmark/v2/renderer/html"
	"github.com/yuin/goldmark/v2/text"
	"github.com/yuin/goldmark/v2/util"
)

func canKeepRune(r rune) bool {
	return r == '-' || unicode.In(r, unicode.L, unicode.M, unicode.Nd, unicode.Nl, unicode.Pc, unicode.Other_Alphabetic)
}

// CleanValue will clean a value to make it safe to be an id
// This function is quite different from the original goldmark function
// and more closely matches the output from the shurcooL sanitizer
// In particular Unicode letters and numbers are a lot more than a-zA-Z0-9...
func CleanValue(value []byte) []byte {
	return bytes.Map(func(r rune) rune {
		switch {
		case r == ' ':
			return '-'
		case canKeepRune(r):
			return unicode.ToLower(r)
		}
		return -1
	}, bytes.TrimSpace(value))
}

// Most of what follows is a subtly changed version of github.com/yuin/goldmark/extension/footnote.go

// A FootnoteLink struct represents a link to a footnote of Markdown
// (PHP Markdown Extra) text.
type FootnoteLink struct {
	ast.BaseInline
	Index int
	Name  []byte
}

// Dump implements Node.Dump.
func (n *FootnoteLink) Dump(_source []byte) *ast.NodeDump {
	return ast.NewNodeDump(n, map[string]any{"Index": n.Index, "Name": string(n.Name)})
}

// KindFootnoteLink is a NodeKind of the FootnoteLink node.
var KindFootnoteLink = ast.NewNodeKind("GiteaFootnoteLink")

// Kind implements Node.Kind.
func (n *FootnoteLink) Kind() ast.NodeKind {
	return KindFootnoteLink
}

// NewFootnoteLink returns a new FootnoteLink node.
func NewFootnoteLink(index int, name []byte) *FootnoteLink {
	n := &FootnoteLink{Index: index, Name: name}
	n.Init(n)
	return n
}

// A FootnoteBackLink struct represents a link to a footnote of Markdown
// (PHP Markdown Extra) text.
type FootnoteBackLink struct {
	ast.BaseInline
	Index int
	Name  []byte
}

// Dump implements Node.Dump.
func (n *FootnoteBackLink) Dump(_source []byte) *ast.NodeDump {
	return ast.NewNodeDump(n, map[string]any{"Index": n.Index, "Name": string(n.Name)})
}

// KindFootnoteBackLink is a NodeKind of the FootnoteBackLink node.
var KindFootnoteBackLink = ast.NewNodeKind("GiteaFootnoteBackLink")

// Kind implements Node.Kind.
func (n *FootnoteBackLink) Kind() ast.NodeKind {
	return KindFootnoteBackLink
}

// NewFootnoteBackLink returns a new FootnoteBackLink node.
func NewFootnoteBackLink(index int, name []byte) *FootnoteBackLink {
	n := &FootnoteBackLink{Index: index, Name: name}
	n.Init(n)
	return n
}

// A Footnote struct represents a footnote of Markdown
// (PHP Markdown Extra) text.
type Footnote struct {
	ast.BaseBlock
	Ref   []byte
	Index int
	Name  []byte
}

// Dump implements Node.Dump.
func (n *Footnote) Dump(_source []byte) *ast.NodeDump {
	return ast.NewNodeDump(n, map[string]any{"Index": n.Index, "Ref": string(n.Ref), "Name": string(n.Name)})
}

// KindFootnote is a NodeKind of the Footnote node.
var KindFootnote = ast.NewNodeKind("GiteaFootnote")

// Kind implements Node.Kind.
func (n *Footnote) Kind() ast.NodeKind {
	return KindFootnote
}

// NewFootnote returns a new Footnote node.
func NewFootnote(ref []byte) *Footnote {
	n := &Footnote{Ref: ref, Index: -1, Name: ref}
	n.Init(n)
	return n
}

// A FootnoteList struct represents footnotes of Markdown
// (PHP Markdown Extra) text.
type FootnoteList struct {
	ast.BaseBlock
	Count int
}

// Dump implements Node.Dump.
func (n *FootnoteList) Dump(_source []byte) *ast.NodeDump {
	return ast.NewNodeDump(n, map[string]any{"Count": n.Count})
}

// KindFootnoteList is a NodeKind of the FootnoteList node.
var KindFootnoteList = ast.NewNodeKind("GiteaFootnoteList")

// Kind implements Node.Kind.
func (n *FootnoteList) Kind() ast.NodeKind {
	return KindFootnoteList
}

// NewFootnoteList returns a new FootnoteList node.
func NewFootnoteList() *FootnoteList {
	n := &FootnoteList{}
	n.Init(n)
	return n
}

var footnoteListKey = parser.NewContextKey()

func findLabelClosure(line []byte) int {
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && i+1 < len(line) && util.IsPunct(line[i+1]):
			i++
		case line[i] == '[':
			return -1
		case line[i] == ']':
			return i
		}
	}
	return -1
}

type footnoteBlockParser struct{}

var defaultFootnoteBlockParser = &footnoteBlockParser{}

// NewFootnoteBlockParser returns a new parser.BlockParser that can parse
// footnotes of the Markdown(PHP Markdown Extra) text.
func NewFootnoteBlockParser() parser.BlockParser {
	return defaultFootnoteBlockParser
}

func (b *footnoteBlockParser) Trigger() []byte {
	return []byte{'['}
}

func (b *footnoteBlockParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, segment := reader.PeekLine()
	pos := pc.BlockOffset()
	if pos < 0 || line[pos] != '[' {
		return nil, parser.NoChildren
	}
	pos++
	if pos > len(line)-1 || line[pos] != '^' {
		return nil, parser.NoChildren
	}
	open := pos + 1
	closure := findLabelClosure(line[pos+1:])
	closes := pos + 1 + closure
	next := closes + 1
	if closure > -1 {
		if next >= len(line) || line[next] != ':' {
			return nil, parser.NoChildren
		}
	} else {
		return nil, parser.NoChildren
	}
	padding := segment.Padding
	label := reader.Source()[segment.Start+open-padding : segment.Start+closes-padding]
	if util.IsBlank(label) {
		return nil, parser.NoChildren
	}
	item := NewFootnote(label)

	pos = next + 1 - padding
	if pos >= len(line) {
		reader.Advance(pos)
		return item, parser.NoChildren
	}
	reader.AdvanceAndSetPadding(pos, padding)
	return item, parser.HasChildren
}

func (b *footnoteBlockParser) Continue(node ast.Node, reader text.Reader, pc parser.Context) parser.State {
	line, _ := reader.PeekLine()
	if util.IsBlank(line) {
		return parser.Continue | parser.HasChildren
	}
	childpos, padding := util.IndentPosition(line, reader.LineOffset(), 4)
	if childpos < 0 {
		return parser.Close
	}
	reader.AdvanceAndSetPadding(childpos, padding)
	return parser.Continue | parser.HasChildren
}

func (b *footnoteBlockParser) Close(node ast.Node, reader text.Reader, pc parser.Context) {
	list, _ := pc.Get(footnoteListKey).(*FootnoteList)
	if list == nil {
		list = NewFootnoteList()
		pc.Set(footnoteListKey, list)
		node.Parent().InsertBefore(node, list)
	}
	node.Parent().RemoveChild(node)
	list.AppendChild(node)
}

func (b *footnoteBlockParser) CanInterruptParagraph() bool {
	return true
}

func (b *footnoteBlockParser) CanAcceptIndentedLine() bool {
	return false
}

type footnoteParser struct{}

var defaultFootnoteParser = &footnoteParser{}

// NewFootnoteParser returns a new parser.InlineParser that can parse
// footnote links of the Markdown(PHP Markdown Extra) text.
func NewFootnoteParser() parser.InlineParser {
	return defaultFootnoteParser
}

func (s *footnoteParser) Trigger() []byte {
	// footnote syntax probably conflict with the image syntax.
	// So we need trigger this parser with '!'.
	return []byte{'!', '['}
}

func (s *footnoteParser) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, segment := block.PeekLine()
	pos := 1
	if len(line) > 0 && line[0] == '!' {
		pos++
	}
	if pos >= len(line) || line[pos] != '^' {
		return nil
	}
	pos++
	if pos >= len(line) {
		return nil
	}
	open := pos
	closure := findLabelClosure(line[pos:])
	if closure < 0 {
		return nil
	}
	closes := pos + closure
	value := block.Source()[segment.Start+open : segment.Start+closes]
	block.Advance(closes + 1)

	list, _ := pc.Get(footnoteListKey).(*FootnoteList)
	if list == nil {
		return nil
	}
	index := 0
	name := []byte{}
	for def := list.FirstChild(); def != nil; def = def.NextSibling() {
		d := def.(*Footnote) //nolint:forcetypeassert // a FootnoteList only holds *Footnote children
		if bytes.Equal(d.Ref, value) {
			if d.Index < 0 {
				list.Count++
				d.Index = list.Count
				val := CleanValue(d.Name)
				if len(val) == 0 {
					val = []byte(strconv.Itoa(d.Index))
				}
				d.Name = pc.IDs().Generate(val, KindFootnote)
			}
			index = d.Index
			name = d.Name
			break
		}
	}
	if index == 0 {
		return nil
	}

	return NewFootnoteLink(index, name)
}

type footnoteASTTransformer struct{}

var defaultFootnoteASTTransformer = &footnoteASTTransformer{}

// NewFootnoteASTTransformer returns a new parser.ASTTransformer that
// insert a footnote list to the last of the document.
func NewFootnoteASTTransformer() parser.ASTTransformer {
	return defaultFootnoteASTTransformer
}

func (a *footnoteASTTransformer) Transform(node *ast.Document, reader text.Reader, pc parser.Context) {
	list, _ := pc.Get(footnoteListKey).(*FootnoteList)
	if list == nil {
		return
	}
	pc.Set(footnoteListKey, nil)
	if list.Count == 0 {
		list.Parent().RemoveChild(list)
		return
	}
	ordered := make([]*Footnote, list.Count)
	for child := range list.Children() {
		footnote, ok := child.(*Footnote)
		if !ok || footnote.Index < 1 {
			continue
		}
		var container ast.Node = footnote
		if last := footnote.LastChild(); ast.IsParagraph(last) {
			container = last
		}
		container.AppendChild(NewFootnoteBackLink(footnote.Index, footnote.Name))
		ordered[footnote.Index-1] = footnote
	}
	list.RemoveChildren()
	for _, footnote := range ordered {
		list.AppendChild(footnote)
	}

	node.AppendChild(list)
}

func renderFootnoteLink(w io.Writer, _source []byte, node ast.Node, entering bool, _rc renderer.Context) (ast.WalkStatus, error) {
	if entering {
		n := node.(*FootnoteLink) //nolint:forcetypeassert // registered for KindFootnoteLink only
		// FIXME: here and below, need to keep the classes
		// literal brackets separate adjacent refs, also where no CSS applies like in mails
		_, _ = fmt.Fprintf(w, `<sup id="fnref:user-content-%s"><a href="#fn:user-content-%s" class="footnote-ref" role="doc-noteref">[%d]</a></sup>`, n.Name, n.Name, n.Index)
	}
	return ast.WalkContinue, nil
}

func renderFootnoteBackLink(w io.Writer, _source []byte, node ast.Node, entering bool, _rc renderer.Context) (ast.WalkStatus, error) {
	if entering {
		n := node.(*FootnoteBackLink) //nolint:forcetypeassert // registered for KindFootnoteBackLink only
		_, _ = fmt.Fprintf(w, ` <a href="#fnref:user-content-%s" class="footnote-backref" role="doc-backlink">&#x21a9;&#xfe0e;</a>`, n.Name)
	}
	return ast.WalkContinue, nil
}

func renderFootnote(w io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	if !entering {
		_, _ = io.WriteString(w, "</li>\n")
		return ast.WalkContinue, nil
	}
	n := node.(*Footnote) //nolint:forcetypeassert // registered for KindFootnote only
	_, _ = fmt.Fprintf(w, `<li id="fn:user-content-%s" role="doc-endnote"`, n.Name)
	if node.Attributes() != nil {
		html.RenderAttributes(w, source, node, html.ListItemAttributeFilter, rc)
	}
	_, _ = io.WriteString(w, ">\n")
	return ast.WalkContinue, nil
}

func renderFootnoteList(w io.Writer, source []byte, node ast.Node, entering bool, rc renderer.Context) (ast.WalkStatus, error) {
	if !entering {
		_, _ = io.WriteString(w, "</ol>\n</div>\n")
		return ast.WalkContinue, nil
	}
	_, _ = io.WriteString(w, `<div class="footnotes" role="doc-endnotes"`)
	if node.Attributes() != nil {
		html.RenderAttributes(w, source, node, html.GlobalAttributeFilter, rc)
	}
	_, _ = io.WriteString(w, ">\n<hr>\n<ol>\n")
	return ast.WalkContinue, nil
}

type footnoteExtension struct{}

// FootnoteExtension represents the Gitea Footnote
var FootnoteExtension = &footnoteExtension{}

func (e *footnoteExtension) ParserOptions(_config *parser.Config) []parser.Option {
	return []parser.Option{
		parser.WithBlockParsers(
			util.Prioritized(NewFootnoteBlockParser(), 999),
		),
		parser.WithInlineParsers(
			util.Prioritized(NewFootnoteParser(), 101),
		),
		parser.WithASTTransformers(
			util.Prioritized(NewFootnoteASTTransformer(), 999),
		),
	}
}

func (e *footnoteExtension) RendererOptions(_config *html.Config) []html.Option {
	return []html.Option{
		html.WithNodeRenderers(map[ast.NodeKind]html.NodeRenderer{
			KindFootnoteLink:     html.NodeRendererFunc(renderFootnoteLink),
			KindFootnoteBackLink: html.NodeRendererFunc(renderFootnoteBackLink),
			KindFootnote:         html.NodeRendererFunc(renderFootnote),
			KindFootnoteList:     html.NodeRendererFunc(renderFootnoteList),
		}),
	}
}
