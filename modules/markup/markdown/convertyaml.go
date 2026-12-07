// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markdown

import (
	"strings"

	"gitea.dev/modules/htmlutil"
	"gitea.dev/modules/svg"

	"github.com/yuin/goldmark/v2/ast"
	east "github.com/yuin/goldmark/v2/extension/ast"
	"github.com/yuin/goldmark/v2/text"
	"go.yaml.in/yaml/v4"
)

var yamlValueDecoder = text.NewDecoder()

func nodeToTable(meta *yaml.Node) ast.Node {
	for meta != nil && meta.Kind == yaml.DocumentNode {
		meta = meta.Content[0]
	}
	if meta == nil {
		return nil
	}
	switch meta.Kind {
	case yaml.MappingNode:
		return mappingNodeToTable(meta)
	case yaml.SequenceNode:
		return sequenceNodeToTable(meta)
	default:
		return ast.NewText(text.NewSingleLineValueFromString(meta.Value, yamlValueDecoder))
	}
}

func mappingNodeToTable(meta *yaml.Node) ast.Node {
	header := east.NewTableHeader()
	valueRow := east.NewTableRow()
	for i := 0; i < len(meta.Content); i += 2 {
		header.AppendChild(ast.N(east.NewTableCell(east.AlignNone), nodeToTable(meta.Content[i])))
		if i+1 < len(meta.Content) {
			valueRow.AppendChild(ast.N(east.NewTableCell(east.AlignNone), nodeToTable(meta.Content[i+1])))
		}
	}
	return ast.N(east.NewTable(), header, ast.N(east.NewTableBody(), valueRow))
}

func sequenceNodeToTable(meta *yaml.Node) ast.Node {
	table := east.NewTable()
	for _, item := range meta.Content {
		table.AppendChild(ast.N(east.NewTableRow(), ast.N(east.NewTableCell(east.AlignNone), nodeToTable(item))))
	}
	return table
}

func nodeToDetails(g *ASTTransformer, meta *yaml.Node) ast.Node {
	for meta != nil && meta.Kind == yaml.DocumentNode {
		meta = meta.Content[0]
	}
	if meta == nil {
		return nil
	}
	if meta.Kind != yaml.MappingNode {
		return nil
	}
	var keys []string
	for i := 0; i < len(meta.Content); i += 2 {
		if meta.Content[i].Kind == yaml.ScalarNode {
			keys = append(keys, meta.Content[i].Value)
		}
	}
	details := NewDetails()
	details.SetAttribute(g.internalVar.Value.SafeAttr("class"), attrValue(g.internalVar.Value.SafeValue("frontmatter-content")))
	summaryInnerHTML := htmlutil.HTMLFormat("%s %s", svg.RenderHTML("octicon-table", 12), strings.Join(keys, ", "))
	return ast.N(details, ast.N(NewSummary(), NewRawHTML(summaryInnerHTML)), nodeToTable(meta))
}
