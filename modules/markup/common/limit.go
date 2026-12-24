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

// NewLimitedParser returns goldmark's parser with tables and strikethrough. It limits nested lists, nested link destinations,
// emphasis delimiters and padded table cells, which need quadratic work or memory otherwise.
func NewLimitedParser(emphasisParser parser.InlineParser) parser.Parser {
	blockParsers := parser.DefaultBlockParsers()
	for i, v := range blockParsers {
		if v.Value == parser.NewListParser() {
			blockParsers[i].Value = &limitedListParser{parser.NewListParser()}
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

const maxOpenBlocksForList = 200 // each list level opens two blocks

// limitedListParser treats deeper list markers as text, goldmark scans the rest of the line again for each marker.
type limitedListParser struct {
	parser.BlockParser
}

func (p *limitedListParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	if len(pc.OpenedBlocks()) >= maxOpenBlocksForList {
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
	return p.InlineParser.Parse(parent, block, pc)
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

const maxPaddedTableCells = 512 * 1024 // per document, the same as in cmark-gfm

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
