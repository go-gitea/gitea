// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"errors"
	"fmt"
	"strings"

	"gitea.dev/modules/httplib"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup/internal"
	"gitea.dev/modules/references"
	"gitea.dev/modules/regexplru"
	"gitea.dev/modules/templates/vars"
	"gitea.dev/modules/translation"
	"gitea.dev/modules/util"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

func ExpandExternalTrackerLinkFormat(format, ownerName, repoName, index string) (string, error) {
	values := map[string]string{"user": ownerName, "repo": repoName, "index": index}
	size := int64(len(format))
	for key, value := range values {
		if placeholder := "{" + key + "}"; len(value) > len(placeholder) {
			size += int64(strings.Count(format, placeholder)) * int64(len(value)-len(placeholder))
		}
	}
	if size > internal.MaxRenderedContentSize() {
		return "", ErrRenderedContentTooLarge
	}
	return vars.ExpandCurlyBrace(format, values)
}

type RenderIssueIconTitleOptions struct {
	OwnerName  string
	RepoName   string
	LinkHref   string
	IssueIndex int64
}

func fullIssuePatternProcessor(ctx *RenderContext, node *html.Node) {
	if ctx.RenderOptions.Metas == nil {
		return
	}
	start := 0
	next := node.NextSibling
	for node != nil && node != next && start < len(node.Data) {
		m := globalVars().issueFullPattern.FindStringSubmatchIndex(node.Data[start:])
		if m == nil {
			return
		}
		for idx := range m {
			if m[idx] != -1 {
				m[idx] += start
			}
		}
		start = m[1]

		// leave links to sub-pages like https://domain/org/repo/pulls/27/files or .../pulls/27/commits/{sha} to the other processors
		if m[1] < len(node.Data) && node.Data[m[1]] == '/' {
			continue
		}

		link := node.Data[m[0]:m[1]]
		siteURL := httplib.ParseGiteaSiteURL(ctx, link)
		if siteURL == nil {
			continue
		}
		isSameRepo := siteURL.OwnerName == ctx.RenderOptions.Metas["user"] && siteURL.RepoName == ctx.RenderOptions.Metas["repo"]

		// external trackers reference local pull requests as "!N", like merge messages
		_, hasExternalTracker := ctx.RenderOptions.Metas["externalTrackerLinkFormat"]
		text := util.Iif(isSameRepo && hasExternalTracker && strings.HasPrefix(siteURL.RepoSubPath, "/pulls/"), "!", "#") + node.Data[m[2]:m[3]]
		// if m[4] and m[5] is not -1, then link is to a comment
		// indicate that in the text by appending (comment)
		if m[4] != -1 && m[5] != -1 {
			if locale, ok := ctx.Value(translation.ContextKey).(translation.Locale); ok {
				text += " " + locale.TrString("repo.from_comment")
			} else {
				text += " (comment)"
			}
		}

		if !isSameRepo {
			text = siteURL.OwnerName + "/" + siteURL.RepoName + text
		}
		replaceContent(node, m[0], m[1], createLink(ctx, link, text, "ref-issue"))
		start = 0
		node = node.NextSibling.NextSibling
	}
}

func createIssueLinkContentWithSummary(ctx *RenderContext, linkHref string, ref *references.RenderizableReference) *html.Node {
	if DefaultRenderHelperFuncs.RenderRepoIssueIconTitle == nil {
		return nil
	}
	h, err := DefaultRenderHelperFuncs.RenderRepoIssueIconTitle(ctx, RenderIssueIconTitleOptions{
		OwnerName:  ref.Owner,
		RepoName:   ref.Name,
		LinkHref:   ctx.RenderHelper.ResolveLink(linkHref, LinkTypeDefault),
		IssueIndex: ref.Index,
	})
	if err != nil {
		log.Error("RenderRepoIssueIconTitle failed: %v", err)
		return nil
	}
	if h == "" {
		return nil
	}
	return &html.Node{Type: html.RawNode, Data: string(ctx.RenderInternal.ProtectSafeAttrs(h))}
}

func issueIndexPatternProcessor(ctx *RenderContext, node *html.Node) {
	if ctx.RenderOptions.Metas == nil {
		return
	}

	// crossLinkOnly: do not parse "#123", only parse "owner/repo#123"
	// if there is no repo in the context, then the "#123" format can't be parsed
	// old logic: crossLinkOnly := ctx.RenderOptions.Metas["mode"] == "document" && !ctx.IsWiki
	crossLinkOnly := ctx.RenderOptions.Metas["markupAllowShortIssuePattern"] != "true"

	var ref *references.RenderizableReference
	var refFinder references.RenderizableReferenceFinder

	next := node.NextSibling
	content := node.Data
	start := 0
	for node != nil && node != next {
		_, hasExternalTracker := ctx.RenderOptions.Metas["externalTrackerLinkFormat"]
		hasInternalTracker := ctx.RenderOptions.Metas["internalTrackerEnabled"] == "true"
		if !hasExternalTracker && !hasInternalTracker {
			hasInternalTracker = true // legacy logic: if no tracker is enabled, fallback to internal
		}
		// Repos with external issue trackers might still need to reference local PRs
		// We need to concern with the first one that shows up in the text, whichever it is
		isNumericStyle := ctx.RenderOptions.Metas["style"] == "" || ctx.RenderOptions.Metas["style"] == IssueNameStyleNumeric
		prOnly := hasExternalTracker && !isNumericStyle
		refNumeric := refFinder.FindNumeric(content, start, prOnly, crossLinkOnly)

		useExtTrackerLink := true
		switch ctx.RenderOptions.Metas["style"] {
		case "", IssueNameStyleNumeric:
			ref = refNumeric
			// when internal tracker is enabled, Numeric (#123) style should only be use for internal tracker
			useExtTrackerLink = !hasInternalTracker
		case IssueNameStyleAlphanumeric:
			ref = refFinder.FindAlphanumeric(content, start)
		case IssueNameStyleRegexp:
			pattern, err := regexplru.UserCache().GetCompiled(ctx.RenderOptions.Metas["regexp"])
			if err != nil {
				return
			}
			ref = refFinder.FindRegexp(content, start, pattern)
		}

		// Repos with external issue trackers might still need to reference local PRs
		// We need to concern with the first one that shows up in the text, whichever it is
		if useExtTrackerLink && !isNumericStyle && refNumeric != nil {
			// If numeric (PR) was found, and it was BEFORE the non-numeric pattern, use that
			// Allow a free-pass when non-numeric pattern wasn't found.
			if ref == nil || refNumeric.RefLocation.Start < ref.RefLocation.Start {
				ref = refNumeric
			}
		}

		if ref == nil {
			return
		}
		offset := start - (len(content) - len(node.Data)) // node.Data is what is left of the content after the previous link
		refStart, refEnd := offset+ref.RefLocation.Start, offset+ref.RefLocation.End
		start += ref.RefLocation.End

		var link *html.Node
		refText := node.Data[refStart:refEnd]
		if useExtTrackerLink && !ref.IsPull {
			res, err := ExpandExternalTrackerLinkFormat(ctx.RenderOptions.Metas["externalTrackerLinkFormat"], ctx.RenderOptions.Metas["user"], ctx.RenderOptions.Metas["repo"], ref.Issue)
			if errors.Is(err, ErrRenderedContentTooLarge) {
				ctx.postProcessSize = internal.MaxRenderedContentSize() + 1 // stops the traversal, postProcess reports the error
				return
			}
			if err != nil {
				// here we could just log the error and continue the rendering
				log.Error("unable to expand template vars for ref %s, err: %v", ref.Issue, err)
			}
			if ctx.postProcessSize += int64(len(res)); ctx.postProcessSize > internal.MaxRenderedContentSize() {
				return
			}

			link = createLink(ctx, res, refText, "ref-issue ref-external-issue")
		} else {
			// Path determines the type of link that will be rendered. It's unknown at this point whether
			// the linked item is actually a PR or an issue. Luckily it's of no real consequence because
			// Gitea will redirect on click as appropriate.
			issueOwner := util.Iif(ref.Owner == "", ctx.RenderOptions.Metas["user"], ref.Owner)
			issueRepo := util.Iif(ref.Owner == "", ctx.RenderOptions.Metas["repo"], ref.Name)
			if isCurrentRepo(ctx, issueOwner, issueRepo) && !ctx.RenderHelper.IsIssueIndexExisting(ref.Index) { // other repos might be private, don't reveal their issues
				continue
			}
			issuePath := util.Iif(ref.IsPull, "pulls", "issues")
			linkHref := fmt.Sprintf("/:root/%s/%s/%s/%s", issueOwner, issueRepo, issuePath, ref.Issue)

			// only render icon+title for whole list items or explicit "#123+" refs, since titles are noisy in prose
			if node.Parent.DataAtom == atom.Li && refStart < 20 && refEnd == len(node.Data) {
				link = createIssueLinkContentWithSummary(ctx, linkHref, ref)
			} else if refEnd < len(node.Data) && node.Data[refEnd] == '+' {
				link = createIssueLinkContentWithSummary(ctx, linkHref, ref)
				if link != nil {
					refEnd++
					start++
				}
			}
			if link == nil {
				link = createLink(ctx, linkHref, refText, "ref-issue")
			}
		}

		if ref.Action == references.XRefActionNone {
			replaceContent(node, refStart, refEnd, link)
			node = node.NextSibling.NextSibling
			continue
		}

		actionStart, actionEnd := offset+ref.ActionLocation.Start, offset+ref.ActionLocation.End
		// Decorate action keywords if actionable
		var keyword *html.Node
		if references.IsXrefActionable(ref, useExtTrackerLink) {
			keyword = createKeyword(ctx, node.Data[actionStart:actionEnd])
		} else {
			keyword = &html.Node{
				Type: html.TextNode,
				Data: node.Data[actionStart:actionEnd],
			}
		}
		spaces := &html.Node{
			Type: html.TextNode,
			Data: node.Data[actionEnd:refStart],
		}
		replaceContentList(node, actionStart, refEnd, []*html.Node{keyword, spaces, link})
		node = node.NextSibling.NextSibling.NextSibling.NextSibling
	}
}
