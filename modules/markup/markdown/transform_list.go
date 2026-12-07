// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markdown

import (
	"html/template"

	"gitea.dev/modules/htmlutil"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/util"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/extension"
)

func (g *ASTTransformer) transformList(ctx *markup.RenderContext, v *ast.List, rc *RenderConfig) {
	for listItem := range v.Children() {
		status, isTask := extension.TaskStatusOf(listItem)
		if !isTask || ctx.RenderOptions.FeedExcerpt {
			continue
		}
		paragraph, ok := listItem.FirstChild().(*ast.Paragraph)
		if !ok {
			continue
		}
		listItem.SetAttribute(g.internalVar.Value.SafeAttr("class"), attrValue(g.internalVar.Value.SafeValue("task-list-item")))
		checked := util.Iif[template.HTML](status == extension.TaskStatusCompleted, ` checked=""`, "")
		checkbox := htmlutil.HTMLFormat(`<input type="checkbox" disabled="" data-source-position="%d"%s>`, rc.metaLength+paragraph.Pos(), checked)
		paragraph.InsertBefore(paragraph.FirstChild(), NewRawHTML(checkbox))
	}

	nestedList := false
	for p := v.Parent(); p != nil; p = p.Parent() {
		if _, ok := p.(*ast.List); ok {
			nestedList = true
			break
		}
	}
	if !nestedList {
		// "dir=auto" should be only added to top-level "ul". https://github.com/go-gitea/gitea/issues/35058
		g.applyElementDir(v)
	}
}
