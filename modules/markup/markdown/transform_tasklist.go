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
)

var (
	reHTMLListItemTag = regexp.MustCompile(`(?i)<li(?:\s[^>]*)?>`)
	// same as GitHub: an optional list marker, then a task box followed by whitespace
	reHTMLListItemTask = regexp.MustCompile(`^[ \t]*(?:(?:[-+*]|\d+\.)[ \t]+)?(\[[ xX]\])(?:\s|$)`)
	reTableCellTask    = regexp.MustCompile(`^\[[ xX]\]$`)
)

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

// transformInlineHTMLTask handles an inline "<li>" (e.g. in a table cell) followed by a task box, like GitHub
func transformInlineHTMLTask(v *ast.RawHTML, source []byte, rc *RenderConfig) {
	if v.Segments.Len() != 1 {
		return
	}
	seg := v.Segments.At(0)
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

// transformHTMLBlockTasks splits an HTML block around the task boxes of its "<li>" items and inserts checkboxes, like GitHub
func transformHTMLBlockTasks(v *ast.HTMLBlock, source []byte, rc *RenderConfig) {
	// skip raw text blocks like <pre>, comments, processing instructions, declarations and CDATA
	if v.HTMLBlockType != ast.HTMLBlockType6 && v.HTMLBlockType != ast.HTMLBlockType7 {
		return
	}
	parent, lines := v.Parent(), v.Lines().Sliced(0, v.Lines().Len())
	block := v
	block.SetLines(text.NewSegments())
	for _, seg := range lines {
		lineStart := seg.Start
		for _, loc := range reHTMLListItemTag.FindAllIndex(source[seg.Start:seg.Stop], -1) {
			tagEnd := lineStart + loc[1]
			boxStart, end, ok := matchHTMLListItemTask(source[:seg.Stop], tagEnd)
			if !ok {
				continue
			}
			block.Lines().Append(seg.WithStop(tagEnd))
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
