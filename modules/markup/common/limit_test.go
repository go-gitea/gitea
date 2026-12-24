// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package common

import (
	"strings"
	"testing"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"

	"github.com/stretchr/testify/assert"
)

func TestLimitedParserTablePaddingLimit(t *testing.T) {
	countTables := func(input string) int {
		p := goldmark.New(goldmark.WithParser(NewLimitedParser(parser.NewEmphasisParser()))).Parser()
		count := 0
		_ = ast.Walk(p.Parse(text.NewReader([]byte(input))), func(node ast.Node, entering bool) (ast.WalkStatus, error) {
			if entering && node.Kind() == east.KindTable {
				count++
			}
			return ast.WalkContinue, nil
		})
		return count
	}

	header := strings.Repeat("|a", 1000) + "\n"
	// goldmark accepts \r as space in delimiter rows, so the padding estimator must recognize them too
	delimiter := strings.Repeat("-\r|", 999) + "-\r" + "\n"
	assert.Equal(t, 1, countTables(header+delimiter+"|b|\n"))                      // a small table is still a table
	assert.Equal(t, 0, countTables(header+delimiter+strings.Repeat("|b|\n", 525))) // over the padded cell budget it stays text
}
