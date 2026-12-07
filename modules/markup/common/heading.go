// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package common

import (
	"bytes"
	"regexp"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/text"
	"github.com/yuin/goldmark/v2/util"
)

var headingAttributeList = regexp.MustCompile(`^\{\s*(?:(?:[#.](?:[^\s[:punct:]]|[-_:.])+|[A-Za-z_:][\w:.-]*\s*=\s*(?:"[^"]*"|[A-Za-z_:][\w:.-]*|[+-]?\d+(?:\.\d*)?(?:[eE][+-]?\d+)?))\s*)*\}$`)

type headingParser struct{ parser.BlockParser }

func WithHeadingAttributes() parser.Option {
	return parser.WithBlockParsers(
		util.Prioritized[parser.BlockParser](headingParser{parser.NewSetextHeadingParser(parser.WithAttribute())}, 99),
		util.Prioritized[parser.BlockParser](headingParser{parser.NewATXHeadingParser(parser.WithAttribute())}, 599),
	)
}

// Close keeps trailing braces as heading text unless they form an {#id .class key=value} list
func (p headingParser) Close(node ast.Node, reader text.Reader, pc parser.Context) {
	p.BlockParser.Close(node, reader, pc)
	heading, ok := node.(*ast.Heading)
	if !ok || len(heading.Attributes()) == 0 || len(heading.Source()) == 0 {
		return
	}
	last := &heading.Source()[len(heading.Source())-1]
	line, _, _ := bytes.Cut(reader.Source()[last.Start:], []byte("\n"))
	rest := bytes.TrimRight(line[last.Len():], " \t\r")
	if idx := bytes.IndexByte(rest, '{'); idx >= 0 && !headingAttributeList.Match(rest[idx:]) {
		heading.RemoveAttributes()
		last.Stop = last.Start + len(bytes.TrimRight(line, " \t\r"))
	}
}
