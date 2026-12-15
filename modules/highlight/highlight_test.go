// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package highlight

import (
	"html/template"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/chroma/v3"
	"github.com/stretchr/testify/assert"
)

func lines(s string) (out []template.HTML) {
	// "" => [], "a" => ["a"], "a\n" => ["a\n"], "a\nb" => ["a\n", "b"] (each line always includes EOL "\n" if it exists)
	out = make([]template.HTML, 0)
	s = strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(s), "\n", ""), `\n`, "\n")
	for {
		if p := strings.IndexByte(s, '\n'); p != -1 {
			out = append(out, template.HTML(s[:p+1]))
			s = s[p+1:]
		} else {
			break
		}
	}
	if s != "" {
		out = append(out, template.HTML(s))
	}
	return out
}

func TestFile(t *testing.T) {
	tests := []struct {
		name      string
		code      string
		want      []template.HTML
		plainWant []template.HTML
		lexerName string
	}{
		{
			name:      "empty.py",
			code:      "",
			want:      lines(""),
			plainWant: lines(""),
			lexerName: "Python",
		},
		{
			name:      "empty.js",
			code:      "",
			want:      lines(""),
			lexerName: "JavaScript",
		},
		{
			name:      "empty.yaml",
			code:      "",
			want:      lines(""),
			lexerName: "YAML",
		},
		{
			name:      "tags.txt",
			code:      "<>",
			want:      lines("&lt;&gt;"),
			lexerName: "Plaintext",
		},
		{
			name:      "tags.py",
			code:      "<>",
			want:      lines(`<span class="o">&lt;&gt;</span>`),
			plainWant: lines("&lt;&gt;"),
			lexerName: "Python",
		},
		{
			name:      "eol-no.py",
			code:      "a=1",
			want:      lines(`<span class="n">a</span><span class="o">=</span><span class="mi">1</span>`),
			plainWant: lines(`a=1`),
			lexerName: "Python",
		},
		{
			name:      "eol-newline1.py",
			code:      "a=1\n",
			want:      lines(`<span class="n">a</span><span class="o">=</span><span class="mi">1</span>\n`),
			plainWant: lines(`a=1\n`),
			lexerName: "Python",
		},
		{
			name: "eol-newline2.py",
			code: "a=1\n\n",
			want: lines(`
<span class="n">a</span><span class="o">=</span><span class="mi">1</span>\n
\n
			`,
			),
			plainWant: lines(`
a=1\n
\n
			`),
			lexerName: "Python",
		},
		{
			name: "empty-line-with-space.py",
			code: strings.ReplaceAll(strings.TrimSpace(`
def:
    a=1

b=''
{space}
c=2
			`), "{space}", "    "),
			want: lines(`
<span class="n">def</span><span class="p">:</span>\n
    <span class="n">a</span><span class="o">=</span><span class="mi">1</span>\n
\n
<span class="n">b</span><span class="o">=</span><span class="s1">&#39;&#39;</span>\n
    \n
<span class="n">c</span><span class="o">=</span><span class="mi">2</span>`,
			),
			plainWant: lines(`
def:\n
    a=1\n
\n
b=&#39;&#39;\n
    \n
c=2`),
			lexerName: "Python",
		},
		{
			name:      "test.sql",
			code:      "--\nSELECT",
			want:      []template.HTML{"<span class=\"c1\">--\n</span>", `<span class="k">SELECT</span>`},
			lexerName: "SQL",
		},
		{
			name: "test.http",
			code: `HTTP/1.0 400 Bad request
Content-Type: text/html

<html></html>`,
			want: lines(`<span class="kr">HTTP</span><span class="o">/</span><span class="m">1.0</span> <span class="m">400</span> <span class="ne">Bad request</span>\n
<span class="n">Content-Type</span><span class="o">:</span> <span class="l">text/html</span>\n
\n
<span class="p">&lt;</span><span class="nt">html</span><span class="p">&gt;&lt;/</span><span class="nt">html</span><span class="p">&gt;</span>`),
			lexerName: "HTTP",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, lexerName := RenderFullFile(tt.name, "", []byte(tt.code))
			assert.Equal(t, tt.want, out)
			assert.Equal(t, tt.lexerName, lexerName)
		})
	}

	for _, tt := range tests {
		if tt.plainWant != nil {
			t.Run("plaintext/"+tt.name, func(t *testing.T) {
				out := renderPlainText([]byte(tt.code))
				assert.Equal(t, tt.plainWant, out)
			})
		}
	}
}

func TestUnsafeSplitHighlightedLines(t *testing.T) {
	ret := UnsafeSplitHighlightedLines("")
	assert.Empty(t, ret)

	ret = UnsafeSplitHighlightedLines("a")
	assert.Len(t, ret, 1)
	assert.Equal(t, "a", string(ret[0]))

	ret = UnsafeSplitHighlightedLines("\n")
	assert.Len(t, ret, 1)
	assert.Equal(t, "\n", string(ret[0]))

	ret = UnsafeSplitHighlightedLines("<span>a</span>\n<span>b\n</span>")
	assert.Len(t, ret, 2)
	assert.Equal(t, "<span>a</span>\n", string(ret[0]))
	assert.Equal(t, "<span>b\n</span>", string(ret[1]))
}

func TestCodeTokensForLinesStopsAfterLastLine(t *testing.T) {
	calls := 0
	tokens := func(yield func(chroma.Token) bool) {
		for _, token := range []chroma.Token{{Type: chroma.Comment, Value: "a\nb\nc\n"}, {Type: chroma.Comment, Value: "d\n"}} {
			calls++
			if !yield(token) {
				return
			}
		}
	}
	assert.Equal(t, []chroma.Token{{Type: chroma.Comment, Value: "b\n"}}, slices.Collect(codeTokensForLines(tokens, []int{1})))
	assert.Equal(t, 1, calls)
}

func TestCodeBlockAttributes(t *testing.T) {
	test := func(t *testing.T, lang string, css, attr template.HTML) {
		t.Helper()
		cssActual, attrActual := CodeBlockAttributes(lang)
		assert.Equal(t, css, cssActual)
		assert.Equal(t, attr, attrActual)
	}
	for _, s := range []string{"", "FALLback", "plainTEXT"} {
		test(t, s, `class="code-block"`, `class="chroma language-text" data-code-language="text"`)
	}
	test(t, "math", `class="code-block is-loading"`, `class="chroma language-math" data-code-language="math"`)
	test(t, "mermaid", `class="code-block is-loading"`, `class="chroma language-mermaid" data-code-language="mermaid"`)
	test(t, "Visual Basic.NET", `class="code-block"`, `class="chroma language-visual_basic_net" data-code-language="Visual Basic.NET"`)
	test(t, "c++-x", `class="code-block"`, `class="chroma language-c___x" data-code-language="c++-x"`)
}

func TestRenderCodeLinesByLexerTimeout(t *testing.T) {
	lexer := DetectChromaLexerByFileName("a.go", "")
	code := "package a\n\nfunc b() {}\n"

	assert.NotEmpty(t, RenderCodeLinesByLexer(lexer, code, []int{0, 2}, time.Minute))
	assert.Nil(t, RenderCodeLinesByLexer(lexer, code, []int{0, 2}, -time.Second))
}
