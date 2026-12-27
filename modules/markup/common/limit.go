// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package common

import (
	"bytes"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	gmutil "github.com/yuin/goldmark/util"
)

// NewLimitedParser returns goldmark's parser with tables and strikethrough. It limits nested lists and quotes, nested link destinations,
// expanded references, emphasis delimiters and padded table cells, which need quadratic work or memory otherwise.
func NewLimitedParser(emphasisParser parser.InlineParser) parser.Parser {
	blockParsers := parser.DefaultBlockParsers()
	for i, v := range blockParsers {
		if p, ok := v.Value.(parser.BlockParser); ok && (p == parser.NewListParser() || p == parser.NewBlockquoteParser()) {
			blockParsers[i].Value = &limitedBlockParser{p}
		}
	}
	linkParser := parser.NewLinkParser()
	return parser.NewParser(
		parser.WithBlockParsers(blockParsers...),
		parser.WithInlineParsers(
			gmutil.Prioritized(parser.NewCodeSpanParser(), 100),
			gmutil.Prioritized(&limitedLinkParser{linkParser, linkParser.(parser.CloseBlocker)}, 200), //nolint:forcetypeassert // goldmark's link parser needs CloseBlock
			gmutil.Prioritized(parser.NewAutoLinkParser(), 300),
			gmutil.Prioritized(parser.NewRawHTMLParser(), 400),
			gmutil.Prioritized(limitedDelimiterParser{emphasisParser}, 500),
			gmutil.Prioritized(limitedDelimiterParser{extension.NewStrikethroughParser()}, 500),
		),
		parser.WithParagraphTransformers(append(
			parser.DefaultParagraphTransformers(),
			gmutil.Prioritized(&limitedTableTransformer{extension.NewTableParagraphTransformer()}, 200),
		)...),
		parser.WithASTTransformers(gmutil.Prioritized(extension.NewTableASTTransformer(), 0)),
	)
}

const maxOpenBlocks = 200 // each list level opens two blocks

// limitedBlockParser treats deeper list and quote markers as text.
type limitedBlockParser struct {
	parser.BlockParser
}

func (p *limitedBlockParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	if len(pc.OpenedBlocks()) >= maxOpenBlocks {
		return nil, parser.NoChildren
	}
	return p.BlockParser.Open(parent, reader, pc)
}

const maxLinkDestinationDepth = 32 // the same as in cmark and goldmark v2

// limitedLinkParser refuses deeply nested destinations, in "[a]([a]([a](..." each one runs to the end of the line.
type limitedLinkParser struct {
	parser.InlineParser
	parser.CloseBlocker
}

func (p *limitedLinkParser) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, _ := block.PeekLine()
	if destination, ok := bytes.CutPrefix(line, []byte("](")); ok && !isLinkDestinationAllowed(destination) {
		return nil
	}
	return p.InlineParser.Parse(parent, block, &limitedReferenceContext{pc, max(minReferencesSize, len(block.Source()))})
}

const minReferencesSize = 100 * 1024 // the same as in cmark

var referencesSizeKey = parser.NewContextKey()

// limitedReferenceContext finds no more references when their copies together exceed the size of the document.
type limitedReferenceContext struct {
	parser.Context
	maxSize int
}

func (c *limitedReferenceContext) Reference(label string) (parser.Reference, bool) {
	reference, ok := c.Context.Reference(label)
	if !ok {
		return nil, false
	}
	size, _ := c.Get(referencesSizeKey).(int)
	if size += len(reference.Destination()) + len(reference.Title()); size > c.maxSize {
		return nil, false
	}
	c.Set(referencesSizeKey, size)
	return reference, true
}

func isLinkDestinationAllowed(destination []byte) bool {
	destination, inAngleBrackets := bytes.CutPrefix(gmutil.TrimLeftSpace(destination), []byte("<"))
	depth := 0
	for i := 0; i < len(destination); i++ {
		switch char := destination[i]; {
		case char == '\\':
			i++
		case inAngleBrackets:
			if char == '<' || char == '>' {
				return char == '>'
			}
		case char == '(':
			depth++
			if depth > maxLinkDestinationDepth {
				return false
			}
		case char == ')' && depth == 0, gmutil.IsSpace(char):
			return true
		case char == ')':
			depth--
		}
	}
	return true
}

const maxDelimitersInBlock = 2000 // long real paragraphs have fewer than 400

var delimitersInBlockKey = parser.NewContextKey()

type limitedDelimiterParser struct {
	parser.InlineParser
}

func (p limitedDelimiterParser) Parse(parent ast.Node, reader text.Reader, pc parser.Context) ast.Node {
	node := p.InlineParser.Parse(parent, reader, pc)
	if delimiter, ok := node.(*parser.Delimiter); ok {
		count := 0
		if delimiter.PreviousDelimiter != nil {
			count, _ = pc.Get(delimitersInBlockKey).(int)
		}
		count++
		pc.Set(delimitersInBlockKey, count)
		if count > maxDelimitersInBlock {
			delimiter.CanOpen, delimiter.CanClose = false, false
		}
	}
	return node
}

var maxPaddedTableCells = 512 * 1024 // per document, cmark-gfm allows as many per table

var paddedTableCellsKey = parser.NewContextKey()

// limitedTableTransformer keeps a table with too many missing cells as text, goldmark adds those to each short row.
type limitedTableTransformer struct {
	parser.ParagraphTransformer
}

func (t *limitedTableTransformer) Transform(node *ast.Paragraph, reader text.Reader, pc parser.Context) {
	lines := node.Lines()
	if lines.Len() < 2 {
		return
	}
	padded, _ := pc.Get(paddedTableCellsKey).(int)
	columns := 0
	for i := range lines.Len() {
		segment := lines.At(i)
		row := bytes.TrimSpace(segment.Value(reader.Source()))
		row = bytes.TrimSuffix(bytes.TrimPrefix(row, []byte("|")), []byte("|"))
		cells := 1 + bytes.Count(row, []byte("|")) - bytes.Count(row, []byte(`\|`))
		if cells > columns && len(bytes.Trim(row, "|:- \t\v\f\r")) == 0 { // only a delimiter row defines columns, the characters match goldmark's isTableDelim
			columns = cells
		}
		padded += max(0, columns-cells)
	}
	if padded <= maxPaddedTableCells {
		pc.Set(paddedTableCellsKey, padded)
		t.ParagraphTransformer.Transform(node, reader, pc)
	}
}
