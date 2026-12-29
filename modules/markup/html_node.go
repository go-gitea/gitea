// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"strconv"
	"strings"

	"gitea.dev/modules/htmlutil"
	"gitea.dev/modules/markup/common"
	"gitea.dev/modules/markup/internal"

	"golang.org/x/net/html"
)

func isAnchorIDUserContent(s string) bool {
	// blackfridayExtRegex is for blackfriday extensions create IDs like fn:user-content-footnote
	// old logic: blackfridayExtRegex = regexp.MustCompile(`[^:]*:user-content-`)
	return strings.HasPrefix(s, "user-content-") || strings.Contains(s, ":user-content-") || isAnchorIDFootnote(s)
}

func isAnchorIDFootnote(s string) bool {
	return strings.HasPrefix(s, "fnref:user-content-") || strings.HasPrefix(s, "fn:user-content-")
}

func isAnchorHrefFootnote(s string) bool {
	return strings.HasPrefix(s, "#fnref:user-content-") || strings.HasPrefix(s, "#fn:user-content-")
}

// isHeadingTag returns true if the node is a heading tag (h1-h6)
func isHeadingTag(node *html.Node) bool {
	return node.Type == html.ElementNode &&
		len(node.Data) == 2 &&
		node.Data[0] == 'h' &&
		node.Data[1] >= '1' && node.Data[1] <= '6'
}

func getNodeText(node *html.Node) string {
	var text strings.Builder
	for child := range node.Descendants() {
		if child.Type == html.TextNode {
			text.WriteString(child.Data)
		}
	}
	return strings.TrimSpace(text.String())
}

// uniqueHeadingID appends "-1", "-2", etc. to repeated IDs, the same as GitHub
func uniqueHeadingID(ctx *RenderContext, id string) string {
	uniqueID := id
	for ctx.HeadingIDCounts[uniqueID] > 0 {
		uniqueID = id + "-" + strconv.Itoa(ctx.HeadingIDCounts[id])
		ctx.HeadingIDCounts[id]++
	}
	return uniqueID
}

func processNodeHeadingAndID(ctx *RenderContext, node *html.Node) {
	// Add user-content- to IDs and "#" links if they don't already have them,
	// and convert the link href to a relative link to the host root
	attrIDVal := ""
	for idx, attr := range node.Attr {
		if attr.Key == "id" {
			attrIDVal = attr.Val
			if !isAnchorIDUserContent(attrIDVal) {
				attrIDVal = "user-content-" + attrIDVal
				node.Attr[idx].Val = attrIDVal
			}
		}
	}

	if !isHeadingTag(node) || !ctx.RenderOptions.EnableHeadingIDGeneration {
		return
	}
	for parent := range node.Ancestors() {
		if isHeadingTag(parent) {
			return // Avoid copying the same text into IDs and TOC entries at every nesting level.
		}
	}

	nodeText := getNodeText(node)
	if attrIDVal == "" {
		cleanedText := common.CleanValue([]byte(nodeText))
		if len(cleanedText) == 0 {
			return
		}
		attrIDVal = uniqueHeadingID(ctx, "user-content-"+string(cleanedText))
		node.Attr = append(node.Attr, html.Attribute{Key: "id", Val: attrIDVal})
	}
	ctx.HeadingIDCounts[attrIDVal] = 1
	if nodeText != "" {
		ctx.TocHeadingItems = append(ctx.TocHeadingItems, &TocHeadingItem{
			HeadingLevel: int(node.Data[1] - '0'),
			AnchorID:     attrIDVal,
			InnerText:    nodeText,
		})
	}
}

func processFootnoteNode(ctx *RenderContext, node *html.Node) {
	for idx, attr := range node.Attr {
		if (attr.Key == "id" && isAnchorIDFootnote(attr.Val)) ||
			(attr.Key == "href" && isAnchorHrefFootnote(attr.Val)) {
			if footnoteContextID := ctx.RenderOptions.Metas["footnoteContextId"]; footnoteContextID != "" {
				node.Attr[idx].Val = attr.Val + "-" + footnoteContextID
			}
			continue
		}
	}
}

func processNodeA(ctx *RenderContext, node *html.Node) {
	for idx, attr := range node.Attr {
		if attr.Key == "href" {
			if anchorID, ok := strings.CutPrefix(attr.Val, "#"); ok {
				if !isAnchorIDUserContent(attr.Val) {
					node.Attr[idx].Val = "#user-content-" + anchorID
				}
			} else {
				node.Attr[idx].Val = ctx.RenderHelper.ResolveLink(attr.Val, LinkTypeDefault)
			}
		}
	}
}

func resolveMediaLinkWithCamo(ctx *RenderContext, link string) string {
	return camoHandleLink(ctx.RenderHelper.ResolveLink(link, LinkTypeMedia))
}

func visitNodeImg(ctx *RenderContext, img *html.Node) (next *html.Node) {
	next = img.NextSibling
	attrSrc, hasLazy := "", false
	for i, imgAttr := range img.Attr {
		hasLazy = hasLazy || imgAttr.Key == "loading" && imgAttr.Val == "lazy"
		if imgAttr.Key != "src" {
			attrSrc = imgAttr.Val
			continue
		}

		imgSrcOrigin := imgAttr.Val
		isLinkable := imgSrcOrigin != "" && !strings.HasPrefix(imgSrcOrigin, "data:")

		// By default, the "<img>" tag should also be clickable,
		// because frontend uses `<img>` to paste the re-scaled image into the Markdown,
		// so it must match the default Markdown image behavior.
		cnt := 0
		for p := img.Parent; isLinkable && p != nil && cnt < 2; p = p.Parent {
			if hasParentAnchor := p.Type == html.ElementNode && p.Data == "a"; hasParentAnchor {
				isLinkable = false
				break
			}
			cnt++
		}
		if isLinkable {
			linkNode := img
			if img.Parent.Data == "picture" {
				linkNode = img.Parent
			}
			wrapper := &html.Node{Type: html.ElementNode, Data: "a", Attr: []html.Attribute{
				{Key: "href", Val: ctx.RenderHelper.ResolveLink(imgSrcOrigin, LinkTypeDefault)},
				{Key: "target", Val: "_blank"},
			}}
			parent := linkNode.Parent
			linkNext := linkNode.NextSibling
			parent.RemoveChild(linkNode)
			parent.InsertBefore(wrapper, linkNext)
			wrapper.AppendChild(linkNode)
			ctx.postProcessSize += approxNodeSize(wrapper)
		}
		imgAttr.Val = resolveMediaLinkWithCamo(ctx, imgSrcOrigin)
		img.Attr[i] = imgAttr
	}
	if !RenderBehaviorForTesting.DisableAdditionalAttributes && !hasLazy && !strings.HasPrefix(attrSrc, "data:") {
		img.Attr = append(img.Attr, html.Attribute{Key: "loading", Val: "lazy"})
	}
	return next
}

func visitNodeVideo(ctx *RenderContext, node *html.Node) {
	for i, attr := range node.Attr {
		if attr.Key != "src" {
			continue
		}
		attr.Val = resolveMediaLinkWithCamo(ctx, attr.Val)
		node.Attr[i] = attr
	}
}

func visitNodePictureSource(ctx *RenderContext, node *html.Node) (next *html.Node) {
	next = node.NextSibling
	estimatedSize, limit := ctx.postProcessSize, internal.MaxRenderedContentSize()
	for attrIdx, attr := range node.Attr {
		if attr.Key != "srcset" {
			continue
		}
		srcsetCandidates := htmlutil.ParseSrcset(attr.Val)
		for i, candidate := range srcsetCandidates {
			srcsetCandidates[i].SrcLink = resolveMediaLinkWithCamo(ctx, candidate.SrcLink)
			if estimatedSize += int64(len(srcsetCandidates[i].SrcLink)); estimatedSize > limit {
				ctx.postProcessSize = estimatedSize
				return next
			}
		}
		attr.Val = htmlutil.EncodeSrcset(srcsetCandidates)
		node.Attr[attrIdx] = attr
	}
	return next
}
