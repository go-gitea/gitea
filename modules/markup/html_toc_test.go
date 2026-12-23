// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup_test

import (
	"io"
	"regexp"
	"strings"
	"testing"

	"gitea.dev/modules/markup"
	"gitea.dev/modules/markup/markdown"
	"gitea.dev/modules/test"

	_ "gitea.dev/modules/markup/orgmode"

	"github.com/stretchr/testify/assert"
)

func TestToCWithHTML(t *testing.T) {
	defer test.MockVariableValue(&markup.RenderBehaviorForTesting.DisableAdditionalAttributes, true)()

	t1 := `tag <a href="link">link</a> and <b>Bold</b>`
	t2 := "code block `<a>`"
	t3 := "markdown **bold**"
	input := `---
include_toc: true
---

# ` + t1 + `
## ` + t2 + `
#### ` + t3 + `
## last
<h2>Outer <div><h3>First</h3> <h3 id="given">Second</h3></div></h2>
`

	renderCtx := markup.NewTestRenderContext().WithEnableHeadingIDGeneration(true)
	resultHTML, err := markdown.RenderString(renderCtx, input)
	assert.NoError(t, err)
	result := string(resultHTML)
	re := regexp.MustCompile(`(?s)<details class="frontmatter-content">.*?</details>`)
	result = re.ReplaceAllString(result, "\n")
	expected := `<details><summary>toc</summary>
<ul>
  <li><a href="#user-content-tag-link-and-bold" rel="nofollow">tag link and Bold</a></li>
  <ul>
    <li><a href="#user-content-code-block-a" rel="nofollow">code block &lt;a&gt;</a></li>
    <ul>
      <ul>
        <li><a href="#user-content-markdown-bold" rel="nofollow">markdown bold</a></li>
      </ul>
    </ul>
    <li><a href="#user-content-last" rel="nofollow">last</a></li>
    <li><a href="#user-content-outer-first-second" rel="nofollow">Outer First Second</a></li>
  </ul>
</ul>
</details>

<h1 id="user-content-tag-link-and-bold">tag <a href="/link" rel="nofollow">link</a> and <b>Bold</b></h1>
<h2 id="user-content-code-block-a">code block <code>&lt;a&gt;</code></h2>
<h4 id="user-content-markdown-bold">markdown <strong>bold</strong></h4>
<h2 id="user-content-last">last</h2>
<h2 id="user-content-outer-first-second">Outer <div><h3>First</h3> <h3 id="user-content-given">Second</h3></div></h2>
`
	assert.Equal(t, expected, result)
}

func TestTocShowInSection(t *testing.T) {
	cases := []struct {
		name, file, content string
		section             markup.TocShowInSectionType
		headings            []string
	}{
		{"MarkdownDefault", "a.md", "# A\n## B", markup.TocShowInSidebar, []string{"A", "B"}},
		{"MarkdownMain", "a.md", "---\ninclude_toc: true\n---\n# A", markup.TocShowInMain, []string{"A"}},
		{"MarkdownHidden", "a.md", "---\ninclude_toc: false\n---\n# A", markup.TocHidden, nil},
		{"Orgmode", "a.org", "* A\n** B", markup.TocShowInSidebar, []string{"A", "B"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			renderCtx := markup.NewTestRenderContext().WithEnableHeadingIDGeneration(true).WithRelativePath(c.file)
			assert.NoError(t, markup.Render(renderCtx, strings.NewReader(c.content), io.Discard))
			assert.Equal(t, c.section, renderCtx.TocShowInSection)
			var headings []string
			for _, item := range renderCtx.TocHeadingItems {
				headings = append(headings, strings.TrimSpace(item.InnerText))
			}
			assert.Equal(t, c.headings, headings)
		})
	}
}
