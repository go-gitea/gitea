// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markdown

import (
	"bytes"
	"context"
	"regexp"
	"strconv"
	"strings"

	"gitea.dev/modules/markup"

	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var (
	reHTMLListItemTag = regexp.MustCompile(`(?i)<li(?:\s[^>]*)?>`)
	// same as GitHub: an optional list marker, then a task box followed by whitespace
	reHTMLListItemTask = regexp.MustCompile(`^[ \t]*(?:(?:[-+*]|\d+\.)[ \t]+)?(\[[ xX]\])(?:\s|$)`)
	reTableCellTask    = regexp.MustCompile(`^\[[ xX]\]$`)
	reInlineHTMLCode   = regexp.MustCompile(`(?i)^<(/?)(?:pre|code)[\s/>]`)
)

// list items inside them are literal content like examples of the task syntax
var htmlCodeTags = map[atom.Atom]bool{atom.Pre: true, atom.Code: true}

func newSourceTaskCheckBox(source []byte, boxStart int, rc *RenderConfig) *east.TaskCheckBox {
	checkBox := east.NewTaskCheckBox(source[boxStart+1] != ' ')
	checkBox.SetAttributeString("data-source-position", []byte(strconv.Itoa(rc.metaLength+boxStart)))
	return checkBox
}

// matchHTMLListItemTask matches a task box right after an HTML "<li>" tag ending at tagEnd, within the same line.
// The returned end includes one following space, so the item text is spaced like a markdown task list item.
func matchHTMLListItemTask(source []byte, tagEnd int) (boxStart, end int, ok bool) {
	line := source[tagEnd:]
	if i := bytes.IndexByte(line, '\n'); i >= 0 {
		line = line[:i+1]
	}
	m := reHTMLListItemTask.FindSubmatchIndex(line)
	if m == nil {
		return 0, 0, false
	}
	boxStart, end = tagEnd+m[2], tagEnd+m[3]
	if end < len(source) && (source[end] == ' ' || source[end] == '\t') {
		end++
	}
	return boxStart, end, true
}

// transformTableCellTask renders a table cell containing only "[ ]" or "[x]" as a checkbox, like GitLab
func transformTableCellTask(v *east.TableCell, source []byte, rc *RenderConfig) {
	if v.Lines().Len() != 1 {
		return
	}
	seg := v.Lines().At(0)
	if !reTableCellTask.Match(seg.Value(source)) {
		return
	}
	for c := v.FirstChild(); c != nil; c = c.NextSibling() {
		if _, ok := c.(*ast.Text); !ok {
			return
		}
	}
	v.RemoveChildren(v)
	v.AppendChild(v, newSourceTaskCheckBox(source, seg.Start, rc))
}

// transformInlineHTMLTask handles an inline "<li>" (e.g. in a table cell) followed by a task box, like GitHub.
// codeDepth tracks the open inline <pre> and <code> tags per parent node.
func transformInlineHTMLTask(v *ast.RawHTML, source []byte, rc *RenderConfig, codeDepth map[ast.Node]int) {
	if v.Segments.Len() != 1 {
		return
	}
	seg := v.Segments.At(0)
	if m := reInlineHTMLCode.FindSubmatch(seg.Value(source)); m != nil {
		if len(m[1]) == 0 {
			codeDepth[v.Parent()]++
		} else if codeDepth[v.Parent()] > 0 {
			codeDepth[v.Parent()]--
		}
		return
	}
	if codeDepth[v.Parent()] > 0 {
		return
	}
	if loc := reHTMLListItemTag.FindIndex(seg.Value(source)); loc == nil || loc[0] != 0 || loc[1] != seg.Len() {
		return
	}
	boxStart, end, ok := matchHTMLListItemTask(source, seg.Stop)
	if !ok {
		return
	}
	// the source up to the end must be plain text nodes, otherwise (e.g. a link) it is not a task
	var texts []*ast.Text
	for n, pos := v.NextSibling(), seg.Stop; pos < end; n = n.NextSibling() {
		t, ok := n.(*ast.Text)
		if !ok || t.Segment.Start != pos {
			return
		}
		texts = append(texts, t)
		pos = t.Segment.Stop
	}
	parent := v.Parent()
	for _, t := range texts {
		if t.Segment.Stop <= end {
			parent.RemoveChild(parent, t)
		} else {
			t.Segment = t.Segment.WithStart(end)
		}
	}
	parent.InsertAfter(parent, v, newSourceTaskCheckBox(source, boxStart, rc))
}

func hasHTMLListItemTaskCandidate(source []byte, lines []text.Segment) bool {
	for _, seg := range lines {
		for _, loc := range reHTMLListItemTag.FindAllIndex(source[seg.Start:seg.Stop], -1) {
			if _, _, ok := matchHTMLListItemTask(source[:seg.Stop], seg.Start+loc[1]); ok {
				return true
			}
		}
	}
	return false
}

// findHTMLListItemTagEnds returns the source positions right after the "<li>" start tags of an HTML block,
// skipping comments, attribute values, raw text like <script> and literal content in <pre> and <code>
func findHTMLListItemTagEnds(source []byte, lines []text.Segment) (tagEnds []int) {
	var buf []byte
	for _, seg := range lines {
		buf = append(buf, source[seg.Start:seg.Stop]...)
	}
	z := html.NewTokenizer(bytes.NewReader(buf))
	pos, line, lineBufStart, codeDepth := 0, 0, 0, 0
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return tagEnds
		}
		pos += len(z.Raw())
		if tt != html.StartTagToken && tt != html.EndTagToken {
			continue
		}
		name, _ := z.TagName()
		tag := atom.Lookup(name)
		switch {
		case htmlCodeTags[tag] && tt == html.StartTagToken:
			codeDepth++
		case htmlCodeTags[tag] && codeDepth > 0:
			codeDepth--
		case tag == atom.Li && tt == html.StartTagToken && codeDepth == 0:
			// a tag ends with ">", so its last byte at pos-1 is in the line that contains it
			for pos-1 >= lineBufStart+lines[line].Len() {
				lineBufStart += lines[line].Len()
				line++
			}
			tagEnds = append(tagEnds, lines[line].Start+pos-lineBufStart)
		}
	}
}

// transformHTMLBlockTasks splits an HTML block around the task boxes of its "<li>" items and inserts checkboxes, like GitHub
func transformHTMLBlockTasks(v *ast.HTMLBlock, source []byte, rc *RenderConfig) {
	// skip raw text blocks like <pre>, comments, processing instructions, declarations and CDATA
	if v.HTMLBlockType != ast.HTMLBlockType6 && v.HTMLBlockType != ast.HTMLBlockType7 {
		return
	}
	lines := v.Lines().Sliced(0, v.Lines().Len())
	if !hasHTMLListItemTaskCandidate(source, lines) {
		return // most HTML blocks have no tasks, avoid tokenizing them
	}
	tagEnds := findHTMLListItemTagEnds(source, lines)
	if len(tagEnds) == 0 {
		return
	}
	parent, block := v.Parent(), v
	block.SetLines(text.NewSegments())
	for _, seg := range lines {
		for ; len(tagEnds) > 0 && tagEnds[0] <= seg.Stop; tagEnds = tagEnds[1:] {
			boxStart, end, ok := matchHTMLListItemTask(source[:seg.Stop], tagEnds[0])
			if !ok {
				continue
			}
			block.Lines().Append(seg.WithStop(tagEnds[0]))
			checkBox := newSourceTaskCheckBox(source, boxStart, rc)
			parent.InsertAfter(parent, block, checkBox)
			block = ast.NewHTMLBlock(v.HTMLBlockType)
			parent.InsertAfter(parent, checkBox, block)
			seg = text.NewSegment(end, seg.Stop)
		}
		block.Lines().Append(seg)
	}
	if block != v {
		block.ClosureLine, v.ClosureLine = v.ClosureLine, text.NewSegment(-1, -1)
	}
}

// TaskStats is the number of tasks and done tasks in markdown content
type TaskStats struct {
	Total int
	Done  int
}

// GetTaskStats counts the task checkboxes the content renders
func GetTaskStats(ctx context.Context, content string) (stats TaskStats) {
	if !strings.Contains(content, "[ ]") && !strings.Contains(content, "[x]") && !strings.Contains(content, "[X]") {
		return stats
	}
	rctx := markup.NewRenderContext(ctx)
	pc := newParserContext(rctx)
	pc.Set(renderConfigKey, &RenderConfig{})
	sharedRender, release := acquireMarkdownRender(rctx)
	defer release()
	doc := sharedRender.converter.Parser().Parse(text.NewReader([]byte(content)), parser.WithContext(pc))
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if checkBox, ok := n.(*east.TaskCheckBox); ok && entering {
			stats.Total++
			if checkBox.IsChecked {
				stats.Done++
			}
		}
		return ast.WalkContinue, nil
	})
	return stats
}
