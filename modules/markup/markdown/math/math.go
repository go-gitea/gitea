// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package math

import (
	"gitea.dev/modules/markup/internal"
	giteaUtil "gitea.dev/modules/util"

	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/renderer/html"
	"github.com/yuin/goldmark/v2/util"
)

type Options struct {
	Enabled                  bool
	ParseInlineDollar        bool // inline $$ xxx $$ text
	ParseInlineParentheses   bool // inline \( xxx \) text
	ParseBlockDollar         bool // block $$ multiple-line $$ text
	ParseBlockSquareBrackets bool // block \[ multiple-line \] text
}

// Extension is a math extension
type Extension struct {
	internalVar *internal.RenderVarMutable[internal.RenderInternal]
	options     Options
}

// NewExtension creates a new math extension with the provided options
func NewExtension(internalVar *internal.RenderVarMutable[internal.RenderInternal], opts ...Options) *Extension {
	opt := giteaUtil.OptionalArg(opts)
	r := &Extension{
		internalVar: internalVar,
		options:     opt,
	}
	return r
}

func (e *Extension) ParserOptions(_config *parser.Config) []parser.Option {
	if !e.options.Enabled {
		return nil
	}

	var inlines []util.PrioritizedValue[parser.InlineParser]
	if e.options.ParseInlineParentheses {
		inlines = append(inlines, util.Prioritized(NewInlineParenthesesParser(), 501))
	}
	inlines = append(inlines, util.Prioritized(NewInlineDollarParser(e.options.ParseInlineDollar), 502))

	return []parser.Option{
		parser.WithInlineParsers(inlines...),
		parser.WithBlockParsers(
			util.Prioritized(NewBlockParser(e.options.ParseBlockDollar, e.options.ParseBlockSquareBrackets), 701),
		),
	}
}

func (e *Extension) RendererOptions(_config *html.Config) []html.Option {
	if !e.options.Enabled {
		return nil
	}
	return []html.Option{
		html.WithNodeRenderers(map[ast.NodeKind]html.NodeRenderer{
			KindBlock:  html.NodeRendererFunc(e.renderBlock),
			KindInline: html.NodeRendererFunc(e.renderInline),
		}),
	}
}
