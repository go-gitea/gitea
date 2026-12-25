// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package common

import (
	"strings"
	"testing"

	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

func TestLimitedParser(t *testing.T) {
	defer test.MockVariableValue(&maxPaddedTableCells, 1000)()
	markdownParser := goldmark.New(goldmark.WithParser(NewLimitedParser(parser.NewEmphasisParser()))).Parser()
	count := func(kind ast.NodeKind, input string) (count int) {
		_ = ast.Walk(markdownParser.Parse(text.NewReader([]byte(input))), func(node ast.Node, entering bool) (ast.WalkStatus, error) {
			if entering && node.Kind() == kind {
				count++
			}
			return ast.WalkContinue, nil
		})
		return count
	}
	repeat := strings.Repeat

	assert.Equal(t, 100, count(ast.KindList, repeat("- ", 1000)+"x"))
	assert.Equal(t, 200, count(ast.KindBlockquote, repeat(">", 1000)+"x"))
	assert.Equal(t, 1001, count(ast.KindEmphasis, repeat("*a* ", 1001)+"\n\n*b*"))

	assert.Equal(t, 1, count(ast.KindLink, "[a]("+repeat("(", 32)+repeat(")", 33)))
	assert.Equal(t, 0, count(ast.KindLink, "[a]("+repeat("(", 33)+repeat(")", 34)))
	assert.Equal(t, 1, count(ast.KindLink, `[a](<b \<c\>>)`))
	assert.Equal(t, 0, count(ast.KindLink, "[a](<b <c>)"))
	assert.Equal(t, 10, count(ast.KindLink, "[a]: "+repeat("b", 10*1024)+"\n\n"+repeat("[a] ", 20)))

	header := repeat("|a", 100) + "\n" + repeat("|-", 100) + "\n"
	assert.Equal(t, 1, count(east.KindTable, header+repeat("|b\n", 10)))
	assert.Equal(t, 1, count(east.KindTable, header+repeat("|b\n", 11)+"\n|a|b\n|-|-\n|c\n"), "only the small table")
	assert.Equal(t, 0, count(east.KindTable, header+repeat(repeat(`\|`, 100)+"\n", 11)), "escaped pipes are text")
	assert.Equal(t, 0, count(east.KindTable, repeat("|a", 100)+"\n"+repeat("|-\r", 100)+"\n"+repeat("|b\n", 11)))
	assert.Equal(t, 1, count(east.KindTable, repeat("a|", 100)+repeat("\ntext", 11)+"\n\n|a\n|-\n"))
	assert.Equal(t, 1, count(east.KindTable, "|a|b|\n|-|-|\n"+repeat("c|d\n", 1001)), "outer pipes are optional")
}
