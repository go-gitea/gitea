// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT
package common

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
)

func renderFootnoteTest(t *testing.T, input string) string {
	var buf strings.Builder
	assert.NoError(t, goldmark.New(goldmark.WithExtensions(FootnoteExtension)).Convert([]byte(input), &buf))
	return buf.String()
}

func TestFootnoteLink(t *testing.T) {
	const fnRef = `<sup id="fnref:user-content-1">`
	assert.Contains(t, renderFootnoteTest(t, "a![^1]\n\n[^1]: note"), "a!"+fnRef)
	assert.NotContains(t, renderFootnoteTest(t, "a!b^1]\n\n[^1]: note"), fnRef)
}

func TestCleanValue(t *testing.T) {
	tests := []struct {
		param  string
		expect string
	}{
		// Github behavior test cases
		{"", ""},
		{"test(0)", "test0"},
		{"test!1", "test1"},
		{"test:2", "test2"},
		{"test*3", "test3"},
		{"test！4", "test4"},
		{"test：5", "test5"},
		{"test*6", "test6"},
		{"test：6 a", "test6-a"},
		{"test：6 !b", "test6-b"},
		{"test：ad # df", "testad--df"},
		{"test：ad #23 df 2*/*", "testad-23-df-2"},
		{"test：ad 23 df 2*/*", "testad-23-df-2"},
		{"test：ad # 23 df 2*/*", "testad--23-df-2"},
		{"Anchors in Markdown", "anchors-in-markdown"},
		{"a_b_c", "a_b_c"},
		{"a-b-c", "a-b-c"},
		{"a-b-c----", "a-b-c----"},
		{"test：6a", "test6a"},
		{"test：a6", "testa6"},
		{"tes a a   a  a", "tes-a-a---a--a"},
		{"  tes a a   a  a  ", "tes-a-a---a--a"},
		{"Header with \"double quotes\"", "header-with-double-quotes"},
		{"Placeholder to force scrolling on link's click", "placeholder-to-force-scrolling-on-links-click"},
		{"tes（）", "tes"},
		{"tes（0）", "tes0"},
		{"tes{0}", "tes0"},
		{"tes[0]", "tes0"},
		{"test【0】", "test0"},
		{"tes…@a", "tesa"},
		{"tes￥& a", "tes-a"},
		{"tes= a", "tes-a"},
		{"tes|a", "tesa"},
		{"tes\\a", "tesa"},
		{"tes/a", "tesa"},
		{"a啊啊b", "a啊啊b"},
		{"c🤔️🤔️d", "c\ufe0f\ufe0fd"},
		{"a⚡a", "aa"},
		{"e.~f", "ef"},
		{"a \u2003 b", "a--b"},
		{"हिन्दी", "हिन्दी"},
		{"m²", "m"},
	}
	for _, test := range tests {
		assert.Equal(t, []byte(test.expect), CleanValue([]byte(test.param)), test.param)
	}
}

func TestFootnoteList(t *testing.T) {
	result := renderFootnoteTest(t, "x[^b] y[^a]\n\n[^a]: first a\n[^b]: b\n[^a]: second a")
	assert.Regexp(t, `(?s)<li id="fn:user-content-b".*<li id="fn:user-content-a".*first a`, result)
	assert.NotContains(t, result, "second a")

	list := NewFootnoteList()
	for list.Count < 100000 {
		list.Count++
		list.used = append(list.used, &Footnote{Index: list.Count})
		list.AppendChild(list, list.used[list.Count-1])
	}
	pc := parser.NewContext()
	pc.Set(footnoteListKey, list)
	start := time.Now()
	defaultFootnoteASTTransformer.Transform(ast.NewDocument(), nil, pc)
	assert.Less(t, time.Since(start), 2*time.Second)

	var refs, defs strings.Builder
	for i := range 20000 {
		fmt.Fprintf(&refs, "[^%c]", '一'+i)
		fmt.Fprintf(&defs, "\n[^%c]:", '一'+i)
	}
	start = time.Now()
	result = renderFootnoteTest(t, refs.String()+"\n"+defs.String())
	assert.Less(t, time.Since(start), 4*time.Second)
	assert.Contains(t, result, `<li id="fn:user-content-id-19999"`)
}
