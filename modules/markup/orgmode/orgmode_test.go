// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package orgmode_test

import (
	"html"
	"os"
	"strings"
	"testing"

	"gitea.dev/modules/markup"
	"gitea.dev/modules/markup/orgmode"
	"gitea.dev/modules/setting"

	"github.com/stretchr/testify/assert"
)

func TestMain(m *testing.M) {
	setting.AppURL = "http://localhost:3000/"
	setting.IsInTesting = true
	os.Exit(m.Run())
}

func testRender(t *testing.T, input, expected string) {
	buffer, err := orgmode.RenderString(markup.NewTestRenderContext(), input)
	assert.NoError(t, err)
	assert.Equal(t, strings.TrimSpace(expected), strings.TrimSpace(buffer))
}

func TestRender_StandardLinks(t *testing.T) {
	testRender(t, "[[https://google.com/]]",
		`<p><a href="https://google.com/">https://google.com/</a></p>`)
	testRender(t, "[[ImageLink.svg][The Image Desc]]",
		`<p><a href="ImageLink.svg">The Image Desc</a></p>`)
}

func TestRender_InternalLinks(t *testing.T) {
	testRender(t, "[[file:test.org][Test]]",
		`<p><a href="test.org">Test</a></p>`)
	testRender(t, "[[./test.org][Test]]",
		`<p><a href="./test.org">Test</a></p>`)
	testRender(t, "[[test.org][Test]]",
		`<p><a href="test.org">Test</a></p>`)
	testRender(t, "[[path/to/test.org][Test]]",
		`<p><a href="path/to/test.org">Test</a></p>`)
}

func TestRender_Media(t *testing.T) {
	testRender(t, "[[file:../../.images/src/02/train.jpg]]",
		`<p><img src="../../.images/src/02/train.jpg" alt="../../.images/src/02/train.jpg"></p>`)
	testRender(t, "[[file:train.jpg]]",
		`<p><img src="train.jpg" alt="train.jpg"></p>`)

	// With description.
	testRender(t, "[[https://example.com][https://example.com/example.svg]]",
		`<p><a href="https://example.com"><img src="https://example.com/example.svg" alt="https://example.com/example.svg"></a></p>`)
	testRender(t, "[[https://example.com][pre https://example.com/example.svg post]]",
		`<p><a href="https://example.com">pre <img src="https://example.com/example.svg" alt="https://example.com/example.svg"> post</a></p>`)
	testRender(t, "[[https://example.com][https://example.com/example.mp4]]",
		`<p><a href="https://example.com"><video src="https://example.com/example.mp4">https://example.com/example.mp4</video></a></p>`)
	testRender(t, "[[https://example.com][pre https://example.com/example.mp4 post]]",
		`<p><a href="https://example.com">pre <video src="https://example.com/example.mp4">https://example.com/example.mp4</video> post</a></p>`)

	// Without description.
	testRender(t, "[[https://example.com/example.svg]]",
		`<p><img src="https://example.com/example.svg" alt="https://example.com/example.svg"></p>`)
	testRender(t, "[[https://example.com/example.mp4]]",
		`<p><video src="https://example.com/example.mp4">https://example.com/example.mp4</video></p>`)

	// test [[LINK][DESCRIPTION]] syntax with "file:" prefix
	testRender(t, `[[https://example.com/][file:https://example.com/foo%20bar.svg]]`,
		`<p><a href="https://example.com/"><img src="https://example.com/foo%20bar.svg" alt="https://example.com/foo%20bar.svg"></a></p>`)
	testRender(t, `[[file:https://example.com/foo%20bar.svg][Goto Image]]`,
		`<p><a href="https://example.com/foo%20bar.svg">Goto Image</a></p>`)
	testRender(t, `[[file:https://example.com/link][https://example.com/image.jpg]]`,
		`<p><a href="https://example.com/link"><img src="https://example.com/image.jpg" alt="https://example.com/image.jpg"></a></p>`)
	testRender(t, `[[file:https://example.com/link][file:https://example.com/image.jpg]]`,
		`<p><a href="https://example.com/link"><img src="https://example.com/image.jpg" alt="https://example.com/image.jpg"></a></p>`)
}

func TestRender_Source(t *testing.T) {
	testRender(t, `#+begin_src c
int a;
#+end_src
`, `<div class="src src-c">
<pre class="code-block"><code class="chroma language-c" data-code-language="c"><span class="kt">int</span> <span class="n">a</span><span class="p">;</span></code></pre>
</div>`)
}

func TestRender_InlineSource(t *testing.T) {
	testRender(t, `a src_c[:exports code]{int a = "<b>";} b`,
		`<p>a <code class="chroma language-c" data-code-language="c"><span class="kt">int</span> <span class="n">a</span> <span class="o">=</span> <span class="s">&#34;&lt;b&gt;&#34;</span><span class="p">;</span></code> b</p>`)
	testRender(t, `a src_math{x^2} b`,
		`<p>a <code class="chroma language-math" data-code-language="math">x^2</code> b</p>`)
	testRender(t, `a @@html:<i>b</i>@@ c`, `<p>a <i>b</i> c</p>`)
}

func TestRender_HeadlineLinks(t *testing.T) {
	testRender(t, `#+OPTIONS: toc:nil
* A
[[*A]] [[*A][desc]] [[*missing]]`, `<div id="outline-container-headline-1" class="outline-2">
<h2 id="headline-1">
A
</h2>
<div id="outline-text-headline-1" class="outline-text-2">
<p><a href="#headline-1">A</a> <a href="#headline-1">desc</a> <a href="*missing">*missing</a></p>
</div>
</div>`)
}

func TestRender_Include(t *testing.T) {
	// other files are not loaded, the keyword is rendered as text
	for _, include := range []string{
		`#+INCLUDE: "./other.org" src text`,
		`#+INCLUDE: "other.org"`,
		`#+INCLUDE: "/etc/passwd" export html`,
	} {
		testRender(t, include, `<pre class="code-block"><code class="chroma language-text" data-code-language="text">`+html.EscapeString(include)+`</code></pre>`)
	}
	testRender(t, "#+SETUPFILE: /etc/passwd\na", `<p>a</p>`)
}
