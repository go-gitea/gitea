// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"slices"
	"strings"

	"gitea.dev/modules/container"

	"golang.org/x/net/html"
)

const (
	// An attribute counts as a node. Content just below the limit needs about 600 MiB of memory, a plain document of the maximum size about 700 MiB.
	maxReopenedHTMLNodes = 4 * 1024 * 1024
	maxOpenHTMLElements  = 512 // html.Parse rejects deeper nesting
)

var (
	// formatting elements are kept in the list of active formatting elements and opened again when their parent closes before them
	formattingHTMLTags = container.SetOf("a", "b", "big", "code", "em", "font", "i", "nobr", "s", "small", "strike", "strong", "tt", "u")
	// these start tags close an open <p> and are inserted without opening the active formatting elements again
	blockHTMLTags = container.SetOf("address", "article", "aside", "blockquote", "button", "center", "dd", "details", "dialog", "dir", "div", "dl", "dt", "fieldset", "figcaption", "figure", "footer", "form", "h1", "h2", "h3", "h4", "h5", "h6", "header", "hgroup", "li", "listing", "main", "menu", "nav", "ol", "p", "plaintext", "pre", "search", "section", "summary", "table", "ul")
	// inserted without opening the active formatting elements again, but without closing a <p>
	plainHTMLTags = container.SetOf("rb", "rp", "rt", "rtc")
	// their content is raw text until the end tag, and the parser does not open the active formatting elements again for it.
	// The tokenizer only treats script, style, textarea, title, xmp and plaintext as raw text on its own, the content of
	// the others is tokenized as markup here, which can only overestimate the reopened nodes.
	rawtextHTMLTags = container.SetOf("iframe", "noembed", "noscript", "script", "style", "textarea", "xmp")
	// void elements that open the active formatting elements again before they are inserted and closed right away
	voidReopenHTMLTags = container.SetOf("area", "br", "embed", "image", "img", "input", "keygen", "wbr")
	// void elements inserted and closed right away without opening anything, hr also closes an open <p>
	voidHTMLTags = container.SetOf("base", "hr", "link", "meta", "param", "source", "track")
	// start tags the parser ignores in body content
	ignoredHTMLTags = container.SetOf("caption", "col", "colgroup", "frame", "head", "tbody", "td", "tfoot", "th", "thead", "tr")
)

// htmlElement is one element the parser would create, tracked by the estimator.
type htmlElement struct {
	name  string
	nodes int    // 1 + the number of attributes, only counted for formatting elements
	raw   string // the source of the start tag, key for the "3 equal elements" rule
	open  bool   // in the stack of open elements
	afe   bool   // in the list of active formatting elements
}

// htmlReopenEstimator simulates the stack of open elements and the list of active formatting
// elements of the HTML parser to count the nodes the parser adds by opening formatting elements again.
type htmlReopenEstimator struct {
	elems    []htmlElement
	oe       []int            // ids of the open elements, bottom to top
	afe      []int            // ids of the active formatting elements, oldest to newest, closed ones are tombstones
	afeDead  int              // tombstones in afe, compacted when they exceed the live entries
	byRaw    map[string][]int // live afe ids per start tag source, for the "3 equal elements" rule
	openA    int              // the id of the active <a>, -1 if there is none
	inRaw    string           // the raw text element whose content is being read, "" if none
	foreign  int              // open svg/math elements, the parser allows CDATA sections in foreign content
	reopened int
}

// reconstruct opens the active formatting elements that are not open, like the parser does before
// inserting text and most inline elements. Each reopened element adds its nodes.
func (e *htmlReopenEstimator) reconstruct() {
	// the parser only reopens the entries above the newest one that is still open
	i := len(e.afe) - 1
	for i >= 0 {
		id := e.afe[i]
		if !e.elems[id].afe {
			i-- // tombstone
			continue
		}
		if e.elems[id].open {
			break
		}
		i--
	}
	for _, id := range e.afe[i+1:] {
		if !e.elems[id].afe {
			continue // tombstone
		}
		e.reopened += e.elems[id].nodes
		e.elems[id].open = true
		e.oe = append(e.oe, id)
	}
	if e.afeDead > len(e.afe)-e.afeDead {
		live := e.afe[:0]
		for _, id := range e.afe {
			if e.elems[id].afe {
				live = append(live, id)
			}
		}
		e.afe, e.afeDead = live, 0
	}
}

// closeActive removes an element from the list of active formatting elements.
func (e *htmlReopenEstimator) closeActive(id int) {
	el := &e.elems[id]
	if !el.afe {
		return
	}
	el.afe = false
	e.afeDead++
	if i := slices.Index(e.byRaw[el.raw], id); i >= 0 {
		e.byRaw[el.raw] = slices.Delete(e.byRaw[el.raw], i, i+1)
	}
	if e.openA == id {
		e.openA = -1
	}
}

// popTo closes the open elements from index i up. Popped formatting elements stay active and are
// opened again by the next reconstruct. The matched element itself is closed for good, unless it is
// a formatting element buried below block elements: the parser's adoption agency leaves residue
// active in that case, which can only be overestimated by keeping it active.
func (e *htmlReopenEstimator) popTo(i int, closeMatch bool) {
	matched := e.oe[i]
	buried := false
	for _, id := range e.oe[i+1:] {
		e.elems[id].open = false
		if !e.elems[id].afe {
			buried = true
		}
		if name := e.elems[id].name; name == "svg" || name == "math" {
			e.foreign--
		}
	}
	e.oe = e.oe[:i]
	e.elems[matched].open = false
	if name := e.elems[matched].name; name == "svg" || name == "math" {
		e.foreign--
	}
	if closeMatch && !buried && e.elems[matched].afe {
		e.closeActive(matched)
	}
}

// closeP closes an open <p> and everything above it, like the block start tags and <hr> do.
func (e *htmlReopenEstimator) closeP() {
	for i := len(e.oe) - 1; i >= 0; i-- {
		if e.elems[e.oe[i]].name == "p" {
			e.popTo(i, true)
			return
		}
	}
}

// push adds a new open element, false when the parser would reject the nesting depth.
func (e *htmlReopenEstimator) push(name, raw string, nodes int, afe bool) bool {
	if len(e.oe) >= maxOpenHTMLElements {
		return false
	}
	e.elems = append(e.elems, htmlElement{name: name, nodes: nodes, raw: raw, open: true, afe: afe})
	id := len(e.elems) - 1
	e.oe = append(e.oe, id)
	if name == "svg" || name == "math" {
		e.foreign++
	}
	if afe {
		e.afe = append(e.afe, id)
		e.byRaw[raw] = append(e.byRaw[raw], id)
		if name == "a" {
			e.openA = id
		}
	}
	return true
}

// startTag simulates the parser's handling of a start tag.
func (e *htmlReopenEstimator) startTag(name, raw string, nodes int) bool {
	switch {
	case ignoredHTMLTags.Contains(name):
		return true // the parser ignores the token
	case voidHTMLTags.Contains(name):
		if name == "hr" {
			e.closeP()
		}
		return true // inserted and closed right away, without opening anything
	case voidReopenHTMLTags.Contains(name):
		e.reconstruct() // inserted and closed right away, but opens the active formatting elements first
		return true
	}
	if name == "a" && e.openA >= 0 {
		// the parser keeps only one link open: a new <a> closes the previous one before reopening anything
		old := e.openA
		e.closeActive(old)
		for i, id := range e.oe {
			if id == old {
				e.oe = append(e.oe[:i], e.oe[i+1:]...)
				e.elems[old].open = false
				break
			}
		}
	}
	// <li>, <dd>, <dt>, <button>, <form>, <nobr>, <option> and <optgroup> close an open element of
	// the same name first, which can leave formatting elements above it active
	if name == "li" || name == "dd" || name == "dt" || name == "button" || name == "form" || name == "nobr" || name == "option" || name == "optgroup" {
		for i := len(e.oe) - 1; i >= 0; i-- {
			if e.elems[e.oe[i]].name == name {
				e.popTo(i, true)
				break
			}
		}
	}
	if name == "xmp" {
		e.closeP()
	}
	// block and plain elements and raw text elements (except <xmp>) are inserted without reopening
	if !blockHTMLTags.Contains(name) && !plainHTMLTags.Contains(name) && (!rawtextHTMLTags.Contains(name) || name == "xmp") {
		e.reconstruct()
	}
	if formattingHTMLTags.Contains(name) {
		if len(e.byRaw[raw]) >= 3 {
			// the parser keeps at most 3 equal elements, the oldest one leaves the active list
			e.closeActive(e.byRaw[raw][0])
		}
		if !e.push(name, raw, nodes, true) {
			return false
		}
	} else if !e.push(name, raw, 0, false) {
		return false
	}
	if rawtextHTMLTags.Contains(name) || name == "plaintext" {
		e.inRaw = name
	}
	return true
}

// endTag simulates the parser's handling of an end tag.
func (e *htmlReopenEstimator) endTag(name string) {
	if e.inRaw == name {
		e.inRaw = ""
	}
	if name == "br" {
		// the parser treats </br> as a <br> start tag
		e.reconstruct()
		return
	}
	for i := len(e.oe) - 1; i >= 0; i-- {
		if e.elems[e.oe[i]].name == name {
			e.popTo(i, true)
			return
		}
	}
	// Not open: in body content a formatting end tag removes the element from the active list,
	// in table and select content the parser ignores the token and the element stays active.
	if formattingHTMLTags.Contains(name) && !e.hasOpen("table") && !e.hasOpen("select") {
		for i := len(e.afe) - 1; i >= 0; i-- {
			id := e.afe[i]
			if e.elems[id].afe && e.elems[id].name == name {
				e.closeActive(id)
				return
			}
		}
	}
}

// hasOpen reports whether an element with the given name is in the stack of open elements.
func (e *htmlReopenEstimator) hasOpen(name string) bool {
	for _, id := range e.oe {
		if e.elems[id].name == name {
			return true
		}
	}
	return false
}

// estimateReopenedHTMLNodes overestimates the nodes the HTML parser adds by opening formatting
// elements again, which happens whenever text or most inline elements are inserted while a
// formatting element is active but not open, for example after its parent was closed.
func estimateReopenedHTMLNodes(content string) int {
	e := &htmlReopenEstimator{byRaw: map[string][]int{}, openA: -1}
	z := html.NewTokenizer(strings.NewReader(content))
	for e.reopened <= maxReopenedHTMLNodes {
		z.AllowCDATA(e.foreign > 0) // the parser allows CDATA sections only in foreign content
		switch z.Next() {
		case html.ErrorToken:
			return e.reopened
		case html.TextToken:
			if e.inRaw == "" && len(z.Text()) > 0 {
				e.reconstruct()
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			token := z.Token()
			name := strings.ToLower(token.Data)
			nodes := 0
			if formattingHTMLTags.Contains(name) {
				nodes = 1 + len(token.Attr)
			}
			if !e.startTag(name, string(z.Raw()), nodes) {
				return e.reopened // the parser would reject the nesting depth anyway
			}
		case html.EndTagToken:
			e.endTag(strings.ToLower(z.Token().Data))
		case html.CommentToken, html.DoctypeToken:
			// no effect on the open elements
		}
	}
	return e.reopened
}
