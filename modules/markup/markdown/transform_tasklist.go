// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markdown

import (
	"bytes"
	"context"
	"regexp"
	"strconv"

	"gitea.dev/modules/markup"
	"gitea.dev/modules/panicx"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"golang.org/x/net/html"
)

var (
	reTaskBox      = regexp.MustCompile(`\[[ xX]\]`)
	reHTMLItemTag  = regexp.MustCompile(`(?i)^<li[\s>]`)
	reHTMLItemTask = regexp.MustCompile(`^\s*((?:(?:[-+*]|\d+\.)[ \t]*)?\[[ xX]\])\s`) // same as GitHub
)

// goldmarkTaskParser also parses boxes after an inline "<li>" like GitHub, and alone in a table cell like GitLab
type goldmarkTaskParser struct {
	parser.InlineParser
}

func goldmarkNewTaskParser() parser.InlineParser {
	return &goldmarkTaskParser{extension.NewTaskCheckBoxParser()}
}

func (s *goldmarkTaskParser) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, segment := block.PeekLine()
	previous := parent.LastChild()
	_, isCell := parent.(*east.TableCell)
	isTask := isCell && previous == nil && len(line) == len("[x]") && reTaskBox.Match(line)
	marker, _ := previous.(*ast.Text)
	if marker != nil {
		previous = marker.PreviousSibling()
	}
	if tag, ok := previous.(*ast.RawHTML); ok {
		tagSegment := tag.Segments.At(tag.Segments.Len() - 1)
		isTask = reHTMLItemTag.Match(tagSegment.Value(block.Source())) && reHTMLItemTask.Match(block.Source()[tagSegment.Stop:segment.Stop])
	}
	if !isTask {
		return s.InlineParser.Parse(parent, block, pc)
	}
	if marker != nil {
		parent.RemoveChild(parent, marker)
	}
	block.Advance(min(len(line), len("[x] ")))
	return east.NewTaskCheckBox(line[1] != ' ')
}

func setTaskPosition(checkBox *east.TaskCheckBox, position int, rc *RenderConfig) {
	checkBox.SetAttributeString("data-source-position", []byte(strconv.Itoa(rc.metaLength+position)))
}

// transformHTMLBlockTasks inserts the split parts before the block, so the surrounding walk does not revisit them
func transformHTMLBlockTasks(block *ast.HTMLBlock, source []byte, rc *RenderConfig) {
	lines := block.Lines()
	content := lines.Value(source)
	if !reTaskBox.Match(content) {
		return
	}

	var tasks [][2]int // start of the optional list marker and end of the task box
	offset := 0
	tokenizer := html.NewTokenizer(bytes.NewReader(content))
	for tokenType := tokenizer.Next(); tokenType != html.ErrorToken; tokenType = tokenizer.Next() {
		offset += len(tokenizer.Raw())
		if name, _ := tokenizer.TagName(); tokenType != html.StartTagToken || string(name) != "li" {
			continue
		}
		if match := reHTMLItemTask.FindSubmatchIndex(content[offset:]); match != nil {
			tasks = append(tasks, [2]int{offset + match[2], offset + match[3]})
		}
	}

	offset = 0
	pending := text.NewSegments()
	for _, line := range lines.Sliced(0, lines.Len()) {
		offset += line.Len()
		toSource := line.Stop - offset
		for ; len(tasks) > 0 && tasks[0][0] < offset; tasks = tasks[1:] {
			start, end := tasks[0][0]+toSource, tasks[0][1]+toSource
			pending.Append(line.WithStop(start))
			before := ast.NewHTMLBlock(block.HTMLBlockType)
			before.SetLines(pending)
			checkBox := east.NewTaskCheckBox(source[end-2] != ' ')
			setTaskPosition(checkBox, end-len("[x]"), rc)
			block.Parent().InsertBefore(block.Parent(), block, before)
			block.Parent().InsertBefore(block.Parent(), block, checkBox)
			pending = text.NewSegments()
			line = text.NewSegment(end+1, line.Stop)
		}
		pending.Append(line)
	}
	block.SetLines(pending)
}

type TaskStats struct {
	Total int
	Done  int
}

// GetTaskStats counts the task checkboxes the content renders
func GetTaskStats(ctx context.Context, content string) (stats TaskStats) {
	if !reTaskBox.MatchString(content) {
		return stats
	}
	defer panicx.Guard("panic in markdown task stats")
	walkParsed(markup.NewRenderContext(ctx), content, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if checkBox, ok := node.(*east.TaskCheckBox); ok && entering {
			stats.Total++
			if checkBox.IsChecked {
				stats.Done++
			}
		}
		return ast.WalkContinue, nil
	})
	return stats
}
