// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"context"
	"fmt"
	"html/template"
	"io"
	"maps"
	"strconv"
	"strings"
	"testing"

	"gitea.dev/modules/reqctx"
	"gitea.dev/modules/setting"
	testModule "gitea.dev/modules/test"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"
)

const (
	TestAppURL  = "http://localhost:3000/"
	TestRepoURL = TestAppURL + "test-owner/test-repo/"
)

// externalIssueLink an HTML link to an alphanumeric-style issue
func externalIssueLink(baseURL, class, name string) string {
	return link(strings.TrimSuffix(baseURL, "/")+"/"+name, class, name)
}

// numericLink an HTML to a numeric-style issue
func numericIssueLink(baseURL, class string, index int, marker string) string {
	return link(strings.TrimSuffix(baseURL, "/")+"/"+strconv.Itoa(index), class, fmt.Sprintf("%s%d", marker, index))
}

// link an HTML link
func link(href, class, contents string) string {
	extra := util.Iif(class != "", ` class="`+class+`"`, "")
	return fmt.Sprintf(`<a href="%s"%s>%s</a>`, href, extra, contents)
}

var numericMetas = map[string]string{
	"externalTrackerLinkFormat":    "https://someurl.com/{user}/{repo}/{index}",
	"user":                         "someUser",
	"repo":                         "someRepo",
	"style":                        IssueNameStyleNumeric,
	"markupAllowShortIssuePattern": "true",
}

var alphanumericMetas = map[string]string{
	"externalTrackerLinkFormat":    "https://someurl.com/{user}/{repo}/{index}",
	"user":                         "someUser",
	"repo":                         "someRepo",
	"style":                        IssueNameStyleAlphanumeric,
	"markupAllowShortIssuePattern": "true",
}

var regexpMetas = map[string]string{
	"externalTrackerLinkFormat": "https://someurl.com/{user}/{repo}/{index}",
	"user":                      "someUser",
	"repo":                      "someRepo",
	"style":                     IssueNameStyleRegexp,
}

// these values should match the TestOrgRepo const above
var localMetas = map[string]string{
	"user":                         "test-owner",
	"repo":                         "test-repo",
	"markupAllowShortIssuePattern": "true",
}

func TestRender_IssueIndexPattern(t *testing.T) {
	// numeric: render inputs without valid mentions
	test := func(s string) {
		testRenderIssueIndexPattern(t, s, s, NewTestRenderContext())
		testRenderIssueIndexPattern(t, s, s, NewTestRenderContext(numericMetas))
	}

	// should not render anything when there are no mentions
	test("")
	test("this is a test")
	test("test 123 123 1234")
	test("#")
	test("# # #")
	test("# 123")
	test("#abcd")
	test("test#1234")
	test("#1234test")
	test("test!1234")
	test("!1234test")
	test(" test !1234test")
	test("/home/gitea/#1234")
	test("/home/gitea/!1234")

	// should not render issue mention without leading space
	test("test#54321 issue")

	// should not render issue mention without trailing space
	test("test #54321issue")
}

func TestRender_IssueIndexPattern2(t *testing.T) {
	setting.AppURL = TestAppURL

	// numeric: render inputs with valid mentions
	test := func(s, expectedFmt, marker string, indices ...int) {
		var path, prefix string
		isExternal := false
		if marker == "!" {
			path = "pulls"
			prefix = "/someUser/someRepo/pulls/"
		} else {
			path = "issues"
			prefix = "https://someurl.com/someUser/someRepo/"
			isExternal = true
		}

		links := make([]any, len(indices))
		for i, index := range indices {
			links[i] = numericIssueLink("/test-owner/test-repo/"+path, "ref-issue", index, marker)
		}
		expectedNil := fmt.Sprintf(expectedFmt, links...)
		testRenderIssueIndexPattern(t, s, expectedNil, NewTestRenderContext(TestAppURL, localMetas))

		class := "ref-issue"
		if isExternal {
			class += " ref-external-issue"
		}

		for i, index := range indices {
			links[i] = numericIssueLink(prefix, class, index, marker)
		}
		expectedNum := fmt.Sprintf(expectedFmt, links...)
		testRenderIssueIndexPattern(t, s, expectedNum, NewTestRenderContext(TestAppURL, numericMetas))
	}

	// should render freestanding mentions
	test("#1234 test", "%s test", "#", 1234)
	test("test #8 issue", "test %s issue", "#", 8)
	test("!1234 test", "%s test", "!", 1234)
	test("test !8 issue", "test %s issue", "!", 8)
	test("test issue #1234", "test issue %s", "#", 1234)
	test("fixes issue #1234.", "fixes issue %s.", "#", 1234)

	// should render mentions in parentheses / brackets
	test("(#54321 issue)", "(%s issue)", "#", 54321)
	test("[#54321 issue]", "[%s issue]", "#", 54321)
	test("test (#9801 extra) issue", "test (%s extra) issue", "#", 9801)
	test("test (!9801 extra) issue", "test (%s extra) issue", "!", 9801)
	test("test (#1)", "test (%s)", "#", 1)

	// should render multiple issue mentions in the same line
	test("#54321 #1243", "%s %s", "#", 54321, 1243)
	test("wow (#54321 #1243)", "wow (%s %s)", "#", 54321, 1243)
	test("(#4)(#5)", "(%s)(%s)", "#", 4, 5)
	test("#1 (#4321) test", "%s (%s) test", "#", 1, 4321)

	// should render with :
	test("#1234: test", "%s: test", "#", 1234)
	test("wow (#54321: test)", "wow (%s: test)", "#", 54321)

	// should render next to non-ASCII characters
	test("修复#1。见（#2）", "修复%s。见（%s）", "#", 1, 2)
	test("「#3」と“#4”、#5～#6🎉", "「%s」と“%s”、%s～%s🎉", "#", 3, 4, 5, 6)
	test("见 #7修复，#8", "见 #7修复，%s", "#", 8)

	metas := maps.Clone(numericMetas)
	metas["externalTrackerLinkFormat"] = "https://someurl.com/{user}/{repo}/{index}/{externalTrackerLinkFormat}"
	testRenderIssueIndexPattern(t, "#1", link("https://someurl.com/someUser/someRepo/1/{externalTrackerLinkFormat}", "ref-issue ref-external-issue", "#1"), NewTestRenderContext(metas))
}

func TestRender_IssueIndexPattern3(t *testing.T) {
	setting.AppURL = TestAppURL

	// alphanumeric: render inputs without valid mentions
	test := func(s string) {
		testRenderIssueIndexPattern(t, s, s, NewTestRenderContext(alphanumericMetas))
	}
	test("")
	test("this is a test")
	test("test 123 123 1234")
	test("#")
	test("# 123")
	test("#abcd")
	test("test #123")
	test("abc-1234")         // issue prefix must be capital
	test("ABc-1234")         // issue prefix must be _all_ capital
	test("ABCDEFGHIJK-1234") // the limit is 10 characters in the prefix
	test("ABC1234")          // dash is required
	test("test ABC- test")   // number is required
	test("test -1234 test")  // prefix is required
	test("testABC-123 test") // leading space is required
	test("test ABC-123test") // trailing space is required
	test("ABC-0123")         // no leading zero
}

func TestRender_IssueIndexPattern4(t *testing.T) {
	setting.AppURL = TestAppURL

	// alphanumeric: render inputs with valid mentions
	test := func(s, expectedFmt string, names ...string) {
		links := make([]any, len(names))
		for i, name := range names {
			links[i] = externalIssueLink("https://someurl.com/someUser/someRepo/", "ref-issue ref-external-issue", name)
		}
		expected := fmt.Sprintf(expectedFmt, links...)
		testRenderIssueIndexPattern(t, s, expected, NewTestRenderContext(alphanumericMetas))
	}
	test("OTT-1234 test", "%s test", "OTT-1234")
	test("test T-12 issue", "test %s issue", "T-12")
	test("test issue ABCDEFGHIJ-1234567890", "test issue %s", "ABCDEFGHIJ-1234567890")
}

func TestRender_IssueIndexPattern5(t *testing.T) {
	setting.AppURL = TestAppURL

	// regexp: render inputs without valid mentions
	test := func(s, expectedFmt, pattern string, ids, names []string) {
		metas := regexpMetas
		metas["regexp"] = pattern
		links := make([]any, len(ids))
		for i, id := range ids {
			links[i] = link("https://someurl.com/someUser/someRepo/"+id, "ref-issue ref-external-issue", names[i])
		}

		expected := fmt.Sprintf(expectedFmt, links...)
		testRenderIssueIndexPattern(t, s, expected, NewTestRenderContext(metas))
	}

	test("abc ISSUE-123 def", "abc %s def",
		`ISSUE-(\d+)`,
		[]string{"123"},
		[]string{"ISSUE-123"},
	)

	test("abc (ISSUE 123) def", "abc %s def",
		`\(ISSUE (\d+)\)`,
		[]string{"123"},
		[]string{"(ISSUE 123)"},
	)

	test("abc ISSUE-123 def", "abc %s def",
		`(ISSUE-(\d+))`,
		[]string{"ISSUE-123"},
		[]string{"ISSUE-123"},
	)

	test("123456: TEST-123456", "%s %s",
		`(\d+):|TEST-(\d+)`,
		[]string{"123456", "123456"},
		[]string{"123456:", "TEST-123456"},
	)

	testRenderIssueIndexPattern(t, "will not match", "will not match", NewTestRenderContext(regexpMetas))

	test("reopens closes 123", "reopens %s", `closes (\d+)`, []string{"123"}, []string{"closes 123"})
	test("abc 123", "abc 123", `(\d*)`, nil, nil)
}

func TestRender_IssueIndexPattern_NoShortPattern(t *testing.T) {
	setting.AppURL = TestAppURL
	metas := map[string]string{
		"format": "https://someurl.com/{user}/{repo}/{index}",
		"user":   "someUser",
		"repo":   "someRepo",
		"style":  IssueNameStyleNumeric,
	}

	testRenderIssueIndexPattern(t, "#1", "#1", NewTestRenderContext(metas))
	testRenderIssueIndexPattern(t, "#1312", "#1312", NewTestRenderContext(metas))
	testRenderIssueIndexPattern(t, "!1", "!1", NewTestRenderContext(metas))

	actual := PostProcessIssueTitle(NewTestRenderContext(metas), "#1")
	assert.Equal(t, template.HTML("#1"), actual)
}

func testRenderIssueIndexPattern(t *testing.T, input, expected string, ctx *RenderContext) {
	var buf strings.Builder
	err := postProcess(ctx, []processor{issueIndexPatternProcessor}, strings.NewReader(input), &buf)
	assert.NoError(t, err)
	assert.Equal(t, expected, buf.String(), "input=%q", input)
}

func TestRender_MentionLookups(t *testing.T) {
	defer testModule.MockVariableValue(&maxMentionLookups, 2)()
	lookups := 0
	defer testModule.MockVariableValue(&DefaultRenderHelperFuncs, &RenderHelperFuncs{
		IsUsernameMentionable: func(_ctx context.Context, username string) bool {
			lookups++
			return !strings.EqualFold(username, "missing")
		},
	})()
	render := func(ctx context.Context, input string) string {
		var buf strings.Builder
		assert.NoError(t, postProcess(NewRenderContext(ctx), []processor{mentionProcessor}, strings.NewReader(input), &buf))
		return buf.String()
	}

	reqCtx := reqctx.NewRequestContextForTest(t)
	render(reqCtx, "@user1 @User1 @missing")
	assert.Equal(t, maxMentionLookups, lookups)
	assert.Equal(t, "@Missing "+link("/User1", "user-mention", "@User1")+" @another", render(reqCtx, "@Missing @User1 @another"))
	assert.Equal(t, maxMentionLookups, lookups)

	assert.Equal(t, link("/another", "user-mention", "@another"), render(t.Context(), "@another"))
	assert.Equal(t, maxMentionLookups+1, lookups)
}

func TestRender_AutoLink(t *testing.T) {
	setting.AppURL = TestAppURL

	test := func(input, expected string) {
		var buffer strings.Builder
		err := PostProcessDefault(NewTestRenderContext(localMetas), strings.NewReader(input), &buffer)
		assert.NoError(t, err)
		assert.Equal(t, strings.TrimSpace(expected), strings.TrimSpace(buffer.String()))
	}

	// render valid issue URLs
	test(TestRepoURL+"issues/3333",
		numericIssueLink(TestRepoURL+"issues", "ref-issue", 3333, "#"))

	// render valid commit URLs
	tmp := TestRepoURL + "commit/d8a994ef243349f321568f9e36d5c3f444b99cae"
	test(tmp, "<a href=\""+tmp+"\" class=\"commit\"><code>d8a994ef24</code></a>")
	tmp += "#diff-2"
	test(tmp, "<a href=\""+tmp+"\" class=\"commit\"><code>d8a994ef24</code>#diff-2</a>")

	// render other commit URLs
	tmp = "https://external-link.gitea.io/go-gitea/gitea/commit/d8a994ef243349f321568f9e36d5c3f444b99cae#diff-2"
	test(tmp, "<a href=\""+tmp+"\">"+tmp+"</a>")
}

func TestRender_FullIssueURLs(t *testing.T) {
	setting.AppURL = TestAppURL
	defer testModule.MockVariableValue(&RenderBehaviorForTesting.DisableAdditionalAttributes, true)()
	testWithMetas := func(metas map[string]string, input, expected string) {
		var result strings.Builder
		err := postProcess(NewTestRenderContext(metas), []processor{fullIssuePatternProcessor}, strings.NewReader(input), &result)
		assert.NoError(t, err)
		assert.Equal(t, expected, result.String())
	}
	test := func(input, expected string) { testWithMetas(localMetas, input, expected) }
	test("Here is a link https://git.osgeo.org/gogs/postgis/postgis/pulls/6 and http://localhost:3000/test-owner/test-repo/issues/4",
		`Here is a link https://git.osgeo.org/gogs/postgis/postgis/pulls/6 and <a href="http://localhost:3000/test-owner/test-repo/issues/4" class="ref-issue">#4</a>`)
	test("Look here http://localhost:3000/person/repo/issues/4",
		`Look here <a href="http://localhost:3000/person/repo/issues/4" class="ref-issue">person/repo#4</a>`)
	test("http://localhost:3000/person/repo/issues/4#issuecomment-1234",
		`<a href="http://localhost:3000/person/repo/issues/4#issuecomment-1234" class="ref-issue">person/repo#4 (comment)</a>`)
	test("http://localhost:3000/test-owner/test-repo/issues/4",
		`<a href="http://localhost:3000/test-owner/test-repo/issues/4" class="ref-issue">#4</a>`)
	test("http://localhost:3000/test-owner/test-repo/issues/4 test",
		`<a href="http://localhost:3000/test-owner/test-repo/issues/4" class="ref-issue">#4</a> test`)
	test("http://localhost:3000/test-owner/test-repo/issues/4?a=1&b=2/3#comment-123 test",
		`<a href="http://localhost:3000/test-owner/test-repo/issues/4?a=1&amp;b=2/3#comment-123" class="ref-issue">#4 (comment)</a> test`)
	test("http://localhost:3000/testOrg/testOrgRepo/pulls/2/files#issuecomment-24",
		"http://localhost:3000/testOrg/testOrgRepo/pulls/2/files#issuecomment-24")
	test("http://localhost:3000/testOrg/testOrgRepo/pulls/2/files",
		"http://localhost:3000/testOrg/testOrgRepo/pulls/2/files")
	test("http://localhost:3000/test-owner/test-repo/pulls/4",
		`<a href="http://localhost:3000/test-owner/test-repo/pulls/4" class="ref-issue">#4</a>`)

	testWithMetas(numericMetas, "Reviewed-on: http://localhost:3000/someUser/someRepo/pulls/4",
		`Reviewed-on: <a href="http://localhost:3000/someUser/someRepo/pulls/4" class="ref-issue">!4</a>`)
	testWithMetas(numericMetas, "http://localhost:3000/someUser/someRepo/issues/4",
		`<a href="http://localhost:3000/someUser/someRepo/issues/4" class="ref-issue">#4</a>`)
	testWithMetas(numericMetas, "http://localhost:3000/person/repo/pulls/4",
		`<a href="http://localhost:3000/person/repo/pulls/4" class="ref-issue">person/repo#4</a>`)
}

func TestRegExp_sha1CurrentPattern(t *testing.T) {
	trueTestCases := []string{
		"d8a994ef243349f321568f9e36d5c3f444b99cae",
		"abcdefabcdefabcdefabcdefabcdefabcdefabcd",
		"(abcdefabcdefabcdefabcdefabcdefabcdefabcd)",
		"[abcdefabcdefabcdefabcdefabcdefabcdefabcd]",
		"abcdefabcdefabcdefabcdefabcdefabcdefabcd.",
		"abcdefabcdefabcdefabcdefabcdefabcdefabcd:",
	}
	falseTestCases := []string{
		"test",
		"abcdefg",
		"e59ff077-2d03-4e6b-964d-63fbaea81f",
		"abcdefghijklmnopqrstuvwxyzabcdefghijklmn",
		"abcdefghijklmnopqrstuvwxyzabcdefghijklmO",
	}

	for _, testCase := range trueTestCases {
		assert.True(t, globalVars().hashCurrentPattern.MatchString(testCase))
	}
	for _, testCase := range falseTestCases {
		assert.False(t, globalVars().hashCurrentPattern.MatchString(testCase))
	}
}

func TestRegExp_shortLinkPattern(t *testing.T) {
	trueTestCases := []string{
		"[[stuff]]",
		"[[]]",
		"[[stuff|title=Difficult name with spaces*!]]",
	}
	falseTestCases := []string{
		"test",
		"abcdefg",
		"[[]",
		"[[",
		"[]",
		"]]",
		"abcdefghijklmnopqrstuvwxyz",
	}

	for _, testCase := range trueTestCases {
		assert.True(t, globalVars().shortLinkPattern.MatchString(testCase))
	}
	for _, testCase := range falseTestCases {
		assert.False(t, globalVars().shortLinkPattern.MatchString(testCase))
	}
}

type countingRenderHelper struct {
	RenderHelper
	calls int
}

func (h *countingRenderHelper) ResolveLink(link, preferLinkType string) string {
	h.calls++
	return h.RenderHelper.ResolveLink(link, preferLinkType)
}

func TestPostProcessSizeLimit(t *testing.T) {
	defer testModule.MockVariableValue(&setting.UI.MaxDisplayFileSize, 100)()
	var out strings.Builder

	ctx := NewTestRenderContext("/" + strings.Repeat("d", 100))
	assert.ErrorIs(t, postProcess(ctx, nil, strings.NewReader(strings.Repeat(`<a href="a"></a>`, 5)), &out), ErrRenderedContentTooLarge)
	helper := &countingRenderHelper{RenderHelper: ctx.RenderHelper}
	ctx.WithHelper(helper)
	assert.ErrorIs(t, postProcess(ctx, nil, strings.NewReader(`<source srcset="`+strings.Repeat("a 1x, ", 40)+`">`), &out), ErrRenderedContentTooLarge)
	assert.Less(t, helper.calls, 40)
	assert.ErrorIs(t, postProcess(ctx, nil, strings.NewReader(strings.Repeat(">", 100)), &out), ErrRenderedContentTooLarge)
	input := strings.NewReader(strings.Repeat("a", 302))
	assert.ErrorIs(t, postProcess(ctx, nil, input, &out), ErrRenderedContentTooLarge)
	assert.Equal(t, 1, input.Len())
	assert.Empty(t, out.String())
	assert.NoError(t, postProcess(ctx, nil, strings.NewReader(strings.Repeat("<br>", 60)), &out))
	assert.Equal(t, strings.Repeat("<br/>", 60), out.String())
	out.Reset()
	assert.NoError(t, postProcess(ctx, nil, strings.NewReader(`<picture><source srcset="a 1x, b 2x"></picture>`), &out))
	assert.Contains(t, out.String(), `d/a 1x, /`)

	metas := maps.Clone(numericMetas)
	metas["externalTrackerLinkFormat"] = strings.Repeat("{index}", 30)
	_, err := ExpandExternalTrackerLinkFormat(metas["externalTrackerLinkFormat"], "", "", "12345678901")
	assert.ErrorIs(t, err, ErrRenderedContentTooLarge) // refused before it is expanded
	assert.ErrorIs(t, postProcess(NewTestRenderContext(metas), []processor{issueIndexPatternProcessor}, strings.NewReader("#12345678901"), &out), ErrRenderedContentTooLarge)
}

func TestPostProcessReopenedElements(t *testing.T) {
	var openTags, linkedBlocks strings.Builder
	for i := range 480 {
		fmt.Fprintf(&openTags, "<b a%d>", i)
		fmt.Fprintf(&linkedBlocks, `<a href="%d"><div><h2>x</h2><svg><path/></svg></div></a>`, i)
	}
	assert.NoError(t, postProcess(NewTestRenderContext(), nil, strings.NewReader(linkedBlocks.String()), io.Discard))
	table := "<table>" + strings.Repeat("<tr><td>1</td><td>2</td><td>3</td><td>4</td></tr>", 60_000) + "</table>"
	assert.NoError(t, postProcess(NewTestRenderContext(), nil, strings.NewReader(`<a href="a" target="_blank" rel="noopener"><div>card</div></a>`+table), io.Discard))
	// 480 formatting elements with one attribute each are reopened at every paragraph text,
	// 4500 paragraphs reopen 4.32M nodes, above the limit of 4M
	content := "<p>" + openTags.String() + "</p>" + strings.Repeat("<p>x</p>", 4500)
	assert.ErrorIs(t, postProcess(NewTestRenderContext(), nil, strings.NewReader(content), io.Discard), ErrRenderedContentTooLarge)

	// an unclosed link with many attributes followed by empty blocks reopens nothing, the parser only sees the original nodes
	repro := `<a a0 a1 a2 a3 a4 a5 a6 a7 a8 a9 href="x">t<p>` + strings.Repeat("<div></div>", 5000)
	assert.NoError(t, postProcess(NewTestRenderContext(), nil, strings.NewReader(repro), io.Discard))
	assert.Less(t, estimateReopenedHTMLNodes(repro), 1000)

	// an incomplete tag swallows the rest of the input, the parser drops it and adds no nodes
	assert.Less(t, estimateReopenedHTMLNodes("<p>"+strings.Repeat("<a ", 1000)), 1000)
	assert.Less(t, estimateReopenedHTMLNodes(strings.Repeat(`<p><b title="a > b">x</b></p>`, 1000)), maxReopenedHTMLNodes)

	countParsedNodes := func(content string) int {
		node, err := html.Parse(strings.NewReader(content))
		require.NoError(t, err)
		count := 1 + len(node.Attr)
		for descendant := range node.Descendants() {
			count += 1 + len(descendant.Attr)
		}
		return count
	}
	paragraphs := strings.Repeat("<p>x</p>", 100)
	for _, setup := range []string{
		"<b %d a b c d e f>",
		"<a %d>" + strings.Repeat("<div>", 9) + "</a>" + strings.Repeat("</div>", 9),
		"<b %d><table></b></table>",
		"<b %d><svg><![CDATA[></svg></b><svg>]]></svg>",
		`<b %d><img alt="</b>">`,
		`<b x=">" %d>`,
		"<textarea><!--</textarea><b %d>-->",
	} {
		var sb strings.Builder
		sb.WriteString("<p>")
		for i := range 40 {
			fmt.Fprintf(&sb, setup, i)
		}
		base := countParsedNodes(sb.String())
		sb.WriteString("</p>" + paragraphs)
		actual := countParsedNodes(sb.String())
		assert.Greater(t, actual, 10*100, "setup: %s", setup)
		// the estimator counts only reopened nodes, the slack covers the structural nodes the parser
		// adds anyway (paragraph and text per repetition) and residues like the imaginary <p> the
		// parser inserts for an unmatched </p>
		assert.GreaterOrEqual(t, estimateReopenedHTMLNodes(sb.String()), actual-base-3*100, "setup: %s", setup)
	}

	assert.Zero(t, estimateReopenedHTMLNodes(`<p><a href="x"><img src="a"/><br><b><time>x</time></b></a> 1 < 2</p>`+paragraphs))
}
