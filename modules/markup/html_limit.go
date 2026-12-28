// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"strings"

	"gitea.dev/modules/container"

	"golang.org/x/net/html"
)

const (
	// An attribute counts as a node. Content just below the limit needs about 600 MiB of memory, a plain document of the maximum size about 700 MiB.
	maxReopenedHTMLNodes = 4 * 1024 * 1024
	maxOpenHTMLElements  = 512       // the HTML parser refuses a deeper nesting
	maxRereadHTMLSize    = 64 * 1024 // normal content needs almost none, only tags inside of another tag are read again
)

var (
	// the HTML parser opens these elements again if one of their parents is closed before them
	formattingHTMLTags = container.SetOf("a", "b", "big", "code", "em", "font", "i", "nobr", "s", "small", "strike", "strong", "tt", "u")
	// these elements neither close other elements nor hide them from an end tag
	inlineHTMLTags = container.SetOf("abbr", "bdi", "bdo", "cite", "del", "dfn", "ins", "kbd", "mark", "picture", "q", "samp", "span", "sub", "sup", "time", "var")
	voidHTMLTags   = container.SetOf("br", "img", "source", "wbr")
)

type htmlInlineElement struct {
	name    string
	content string // starts with the tag
}

// htmlReopenEstimator overestimates the nodes the HTML parser adds by opening formatting elements again.
type htmlReopenEstimator struct {
	inline            []htmlInlineElement
	seen              map[string]int // the parser keeps at most 3 equal elements
	open, nodes, size int            // open elements, their nodes, the nodes of the largest one
	linkNodes         int            // the parser keeps only one link open
	reopened          int
	unread            int // bytes that can still be read to count attributes
}

func (e *htmlReopenEstimator) addOpen(content string) {
	tokenizer := html.NewTokenizer(strings.NewReader(content))
	tokenType := tokenizer.Next()
	tag := string(tokenizer.Raw())
	if e.unread -= len(tag); e.unread < 0 {
		e.reopened = maxReopenedHTMLNodes + 1
	}
	if tokenType == html.ErrorToken {
		return // the content ends inside the tag
	}
	if e.open < maxOpenHTMLElements {
		if e.seen[tag] == 3 {
			return
		}
		e.seen[tag]++
	}
	token := tokenizer.Token()
	nodes := 1 + len(token.Attr)
	if token.Data == "a" {
		e.linkNodes = max(e.linkNodes, nodes)
		return
	}
	e.open, e.nodes, e.size = e.open+1, e.nodes+nodes, max(e.size, nodes)
}

func (e *htmlReopenEstimator) closeParent() {
	for _, elem := range e.inline {
		if formattingHTMLTags.Contains(elem.name) {
			e.addOpen(elem.content)
		}
	}
	e.inline = e.inline[:0]
	e.reopened += min(e.nodes, maxOpenHTMLElements*e.size) + e.linkNodes
}

func estimateReopenedHTMLNodes(content string) int {
	e := &htmlReopenEstimator{seen: map[string]int{}, unread: len(content) + maxRereadHTMLSize}
	for e.reopened <= maxReopenedHTMLNodes {
		start := strings.IndexByte(content, '<')
		if start == -1 || start == len(content)-1 {
			break
		}
		remaining := content[start:]
		segment := remaining
		if next := strings.IndexByte(remaining[1:], '<'); next != -1 {
			segment = remaining[:next+1]
		}
		content = remaining[len(segment):]
		if !isHTMLMarkupStart(remaining[1]) {
			continue // "<" is text
		}
		name, isEndTag, isPlain := parseHTMLTag(segment)
		isFormatting := !isEndTag && formattingHTMLTags.Contains(name)
		last := len(e.inline) - 1
		switch {
		case isPlain && isEndTag && last >= 0 && e.inline[last].name == name:
			e.inline = e.inline[:last]
		case isPlain && !isEndTag && voidHTMLTags.Contains(name):
		case isPlain && !isEndTag && last < maxOpenHTMLElements && (isFormatting || inlineHTMLTags.Contains(name)):
			e.inline = append(e.inline, htmlInlineElement{name, segment})
		default:
			e.closeParent()
			if isFormatting {
				e.addOpen(remaining)
			}
		}
	}
	return e.reopened
}

// parseHTMLTag reports a tag as plain if nothing in it could make the HTML parser see another end, like ">" in an attribute.
func parseHTMLTag(segment string) (name string, isEndTag, isPlain bool) {
	tag, _, isComplete := strings.Cut(segment[1:], ">")
	tag, isEndTag = strings.CutPrefix(tag, "/")
	end := 0
	for end < len(tag) && ('a' <= tag[end]|0x20 && tag[end]|0x20 <= 'z' || '0' <= tag[end] && tag[end] <= '9') {
		end++
	}
	isPlain = isComplete && (end == len(tag) || end > 0 && globalVars().plainAttrsPattern.MatchString(tag[end:]))
	return strings.ToLower(tag[:end]), isEndTag, isPlain
}

func isHTMLMarkupStart(b byte) bool {
	return b == '/' || b == '!' || b == '?' || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z'
}
