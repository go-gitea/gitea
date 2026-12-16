// Copyright 2019 Yusuke Inuzuka
// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

// Most of this file is a subtly changed version of github.com/yuin/goldmark/extension/linkify.go

package common

import (
	"bytes"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// linkStopPunct is prose punctuation that ends a link. Full-width brackets and quotes are
// intended terminators (e.g. "（https://example.com/a）"), and non-ASCII spaces such as U+3000
// end a link too (see linkPrefix). "・" (U+30FB) is absent on purpose, as in
// "https://ja.wikipedia.org/wiki/ジョン・レノン".
const linkStopPunct = "。，、；：！？…“”‘’（）【】《》「」『』〈〉〔〕"

// linkPrefix returns the length of the longest prefix of s that may still be part of a link,
// so "https://example.com/a，b" links only "https://example.com/a".
func linkPrefix(s string) int {
	for i, r := range s {
		if r >= utf8.RuneSelf && (unicode.IsSpace(r) || strings.ContainsRune(linkStopPunct, r)) {
			return i
		}
	}
	return len(s)
}

// trimLinkMatch shortens m, a link matched in s, to end before prose punctuation. If the
// shortened prefix is no longer a link (e.g. "https://，"), m is left unchanged.
func trimLinkMatch(s string, m []int) {
	if n := linkPrefix(s[m[0]:m[1]]); n > 0 && n < m[1]-m[0] && looksLikeLink(s[m[0]:m[0]+n]) {
		m[1] = m[0] + n
	}
}

// matchTrimmed returns the first match of re in s, shortened to end before prose punctuation.
func matchTrimmed(s string, re *regexp.Regexp) []int {
	m := re.FindStringIndex(s)
	if m == nil {
		return nil
	}
	trimLinkMatch(s, m)
	return m
}

// LinkifyMatch returns the first auto-linkable URL match in s, trimmed of trailing prose punctuation.
func LinkifyMatch(s string) []int {
	return matchTrimmed(s, GlobalVars().LinkifyRegex)
}

// looksLikeLink reports false for a prefix that is only a scheme or a bare dot, which happens
// when a match starts with punctuation, e.g. "https://，".
func looksLikeLink(s string) bool {
	if i := strings.Index(s, "://"); i > 0 {
		return i+3 < len(s)
	}
	if m := GlobalVars().schemeRegexp.FindStringIndex(s); m != nil {
		return m[1] < len(s)
	}
	return strings.Contains(s, ".") && !strings.HasSuffix(s, ".")
}

type linkifyParser struct{}

var defaultLinkifyParser = &linkifyParser{}

// NewLinkifyParser return a new InlineParser can parse
// text that seems like a URL.
func NewLinkifyParser() parser.InlineParser {
	return defaultLinkifyParser
}

func (s *linkifyParser) Trigger() []byte {
	// ' ' indicates any white spaces and a line head
	return []byte{' ', '*', '_', '~', '('}
}

var (
	protoHTTP  = []byte("http:")
	protoHTTPS = []byte("https:")
	protoFTP   = []byte("ftp:")
	domainWWW  = []byte("www.")
)

func (s *linkifyParser) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	if pc.IsInLinkLabel() {
		return nil
	}
	line, segment := block.PeekLine()
	consumes := 0
	start := segment.Start
	c := line[0]
	// advance if current position is not a line head.
	if c == ' ' || c == '*' || c == '_' || c == '~' || c == '(' {
		consumes++
		start++
		line = line[1:]
	}

	var m []int
	var protocol []byte
	typ := ast.AutoLinkURL
	if bytes.HasPrefix(line, protoHTTP) || bytes.HasPrefix(line, protoHTTPS) || bytes.HasPrefix(line, protoFTP) {
		m = matchTrimmed(string(line), GlobalVars().LinkifyRegex)
	}
	if m == nil && bytes.HasPrefix(line, domainWWW) {
		m = matchTrimmed(string(line), GlobalVars().wwwURLRegexp)
		protocol = []byte("http")
	}
	if m != nil {
		lastChar := line[m[1]-1]
		if lastChar == '.' {
			m[1]--
		} else if lastChar == ')' {
			closing := 0
			for i := m[1] - 1; i >= m[0]; i-- {
				switch line[i] {
				case ')':
					closing++
				case '(':
					closing--
				}
			}
			if closing > 0 {
				m[1] -= closing
			}
		} else if lastChar == ';' {
			// exclude HTML entity reference, e.g.: exclude "&nbsp;" from "http://example.com?foo=1&nbsp;"
			i := m[1] - 2
			for ; i >= m[0]; i-- {
				if util.IsAlphaNumeric(line[i]) {
					continue
				}
				break
			}
			if i != m[1]-2 {
				if line[i] == '&' {
					m[1] = i
				}
			}
		}
	}
	if m == nil {
		if len(line) > 0 && util.IsPunct(line[0]) {
			return nil
		}
		typ = ast.AutoLinkEmail
		stop := util.FindEmailIndex(line)
		if stop < 0 {
			return nil
		}
		at := bytes.IndexByte(line, '@')
		m = []int{0, stop, at, stop - 1}
		if bytes.IndexByte(line[m[2]:m[3]], '.') < 0 {
			return nil
		}
		lastChar := line[m[1]-1]
		if lastChar == '.' {
			m[1]--
		}
		if m[1] < len(line) {
			nextChar := line[m[1]]
			if nextChar == '-' || nextChar == '_' {
				return nil
			}
		}
	}

	if consumes != 0 {
		s := segment.WithStop(segment.Start + 1)
		ast.MergeOrAppendTextSegment(parent, s)
	}
	consumes += m[1]
	block.Advance(consumes)
	n := ast.NewTextSegment(text.NewSegment(start, start+m[1]))
	link := ast.NewAutoLink(typ, n)
	link.Protocol = protocol
	return link
}

func (s *linkifyParser) CloseBlock(parent ast.Node, pc parser.Context) {
	// nothing to do
}

type linkify struct{}

// Linkify is an extension that allow you to parse text that seems like a URL.
var Linkify = &linkify{}

func (e *linkify) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(
		parser.WithInlineParsers(
			util.Prioritized(NewLinkifyParser(), 999),
		),
	)
}
