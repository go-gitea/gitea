// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup_test

import (
	"context"
	"errors"
	"html/template"
	"strings"
	"testing"

	"gitea.dev/modules/htmlutil"
	"gitea.dev/modules/markup"
	"gitea.dev/modules/markup/markdown"
	testModule "gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRender_IssueList(t *testing.T) {
	defer testModule.MockVariableValue(&markup.RenderBehaviorForTesting.DisableAdditionalAttributes, true)()
	markup.Init(&markup.RenderHelperFuncs{
		RenderRepoIssueIconTitle: func(ctx context.Context, opts markup.RenderIssueIconTitleOptions) (template.HTML, error) {
			return htmlutil.HTMLFormat("<div>issue #%d</div>", opts.IssueIndex), nil
		},
	})

	test := func(input, expected string) {
		rctx := markup.NewTestRenderContext(markup.TestAppURL, map[string]string{
			"user": "test-user", "repo": "test-repo",
			"markupAllowShortIssuePattern": "true",
			"footnoteContextId":            "12345",
		})
		out, err := markdown.RenderString(rctx, input)
		require.NoError(t, err)
		assert.Equal(t, strings.TrimSpace(expected), strings.TrimSpace(string(out)))
	}

	for _, tc := range []struct {
		name, input, expected string
	}{
		{
			"NormalIssueRef", "#12345",
			`<p><a href="/test-user/test-repo/issues/12345" class="ref-issue" rel="nofollow">#12345</a></p>`,
		},
		{"ListIssueRef", "* #12345", `<ul>
<li><div>issue #12345</div></li>
</ul>`},
		{"ListIssueRefNormal", "* foo #12345 bar", `<ul>
<li>foo <a href="/test-user/test-repo/issues/12345" class="ref-issue" rel="nofollow">#12345</a> bar</li>
</ul>`},
		{"ListTodoIssueRef", "* [ ] #12345", `<ul>
<li class="task-list-item"><input type="checkbox" disabled="" data-source-position="2"/><div>issue #12345</div></li>
</ul>`},
		{
			"IssueFootnote", "foo[^1][^2]\n\n[^1]: bar\n[^2]: baz",
			`<p>foo<sup id="fnref:user-content-1-12345"><a href="#fn:user-content-1-12345" rel="nofollow">[1]</a></sup><sup id="fnref:user-content-2-12345"><a href="#fn:user-content-2-12345" rel="nofollow">[2]</a></sup></p>
<div>
<hr/>
<ol>
<li id="fn:user-content-1-12345">
<p>bar <a href="#fnref:user-content-1-12345" rel="nofollow">↩︎</a></p>
</li>
<li id="fn:user-content-2-12345">
<p>baz <a href="#fnref:user-content-2-12345" rel="nofollow">↩︎</a></p>
</li>
</ol>
</div>`,
		},
	} {
		t.Run(tc.name, func(_t *testing.T) {
			test(tc.input, tc.expected)
		})
	}
}

func TestRender_IssueInlineTitle(t *testing.T) {
	defer testModule.MockVariableValue(&markup.RenderBehaviorForTesting.DisableAdditionalAttributes, true)()
	oldRenderHelperFuncs := markup.DefaultRenderHelperFuncs
	defer func() { markup.DefaultRenderHelperFuncs = oldRenderHelperFuncs }()

	markup.Init(&markup.RenderHelperFuncs{
		RenderRepoIssueIconTitle: func(_ context.Context, opts markup.RenderIssueIconTitleOptions) (template.HTML, error) {
			switch opts.IssueIndex {
			case 403:
				return `<span>LEAKED TITLE</span>`, errors.New("permission denied")
			case 404:
				return "", nil
			}
			if opts.OwnerName != "" {
				return htmlutil.HTMLFormat(`<a href="%s">%s/%s#%d title</a>`, opts.LinkHref, opts.OwnerName, opts.RepoName, opts.IssueIndex), nil
			}
			return htmlutil.HTMLFormat(`<a href="%s">#%d title</a>`, opts.LinkHref, opts.IssueIndex), nil
		},
	})

	localMetas := map[string]string{
		"user":                         "test-user",
		"repo":                         "test-repo",
		"markupAllowShortIssuePattern": "true",
	}
	externalMetas := map[string]string{
		"externalTrackerLinkFormat":    "https://someurl.com/{user}/{repo}/{index}",
		"user":                         "test-user",
		"repo":                         "test-repo",
		"style":                        markup.IssueNameStyleNumeric,
		"markupAllowShortIssuePattern": "true",
	}
	render := func(input string, metas map[string]string) string {
		out, err := markdown.RenderString(markup.NewTestRenderContext(markup.TestAppURL, metas), input)
		require.NoError(t, err)
		return string(out)
	}
	test := func(input, expected string) {
		assert.Equal(t, expected, strings.TrimSpace(render(input, localMetas)))
	}

	test("blocked until #123+ is done",
		`<p>blocked until <a href="/test-user/test-repo/issues/123" rel="nofollow">#123 title</a> is done</p>`)
	test("see other-owner/other-repo#456+.",
		`<p>see <a href="/other-owner/other-repo/issues/456" rel="nofollow">other-owner/other-repo#456 title</a>.</p>`)
	test("(#123+), [#124+]",
		`<p>(<a href="/test-user/test-repo/issues/123" rel="nofollow">#123 title</a>), [<a href="/test-user/test-repo/issues/124" rel="nofollow">#124 title</a>]</p>`)
	test("#123+ then #124 and #125+ and other-owner/other-repo#126+",
		`<p><a href="/test-user/test-repo/issues/123" rel="nofollow">#123 title</a> then <a href="/test-user/test-repo/issues/124" class="ref-issue" rel="nofollow">#124</a> and <a href="/test-user/test-repo/issues/125" rel="nofollow">#125 title</a> and <a href="/other-owner/other-repo/issues/126" rel="nofollow">other-owner/other-repo#126 title</a></p>`)
	test("#123+1 #124++ #125+abc #126+字 #127+.",
		`<p>#123+1 #124++ #125+abc #126+字 <a href="/test-user/test-repo/issues/127" rel="nofollow">#127 title</a>.</p>`)
	test("plain #123 and [#124+](https://example.com) and `#125+`",
		`<p>plain <a href="/test-user/test-repo/issues/123" class="ref-issue" rel="nofollow">#123</a> and <a href="https://example.com" rel="nofollow">#124+</a> and <code>#125+</code></p>`)
	test("* #123", `<ul>
<li><a href="/test-user/test-repo/issues/123" rel="nofollow">#123 title</a></li>
</ul>`)
	test("* #123+", `<ul>
<li><a href="/test-user/test-repo/issues/123" rel="nofollow">#123 title</a></li>
</ul>`)
	test("* foo #123+ bar", `<ul>
<li>foo <a href="/test-user/test-repo/issues/123" rel="nofollow">#123 title</a> bar</li>
</ul>`)
	test("closes #123+ and fixes #124",
		`<p>closes <a href="/test-user/test-repo/issues/123" rel="nofollow">#123 title</a> and <span class="issue-keyword">fixes</span> <a href="/test-user/test-repo/issues/124" class="ref-issue" rel="nofollow">#124</a></p>`)

	fallback := strings.TrimSpace(render("blocked #403+ and #404+ and #405+.", localMetas))
	assert.Equal(t,
		`<p>blocked <a href="/test-user/test-repo/issues/403" class="ref-issue" rel="nofollow">#403</a>+ and <a href="/test-user/test-repo/issues/404" class="ref-issue" rel="nofollow">#404</a>+ and <a href="/test-user/test-repo/issues/405" rel="nofollow">#405 title</a>.</p>`,
		fallback)
	assert.NotContains(t, fallback, "LEAKED TITLE")

	assert.Equal(t,
		`<p>tracker <a href="https://someurl.com/test-user/test-repo/123" class="ref-issue ref-external-issue" rel="nofollow">#123</a>+</p>`,
		strings.TrimSpace(render("tracker #123+", externalMetas)))
}
