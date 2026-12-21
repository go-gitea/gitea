// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"errors"
	"fmt"
	"strconv"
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
	issueIndex, _ := strconv.ParseInt(ref.Issue, 10, 64)
	h, err := DefaultRenderHelperFuncs.RenderRepoIssueIconTitle(ctx, RenderIssueIconTitleOptions{
		OwnerName:  ref.Owner,
		RepoName:   ref.Name,
		LinkHref:   ctx.RenderHelper.ResolveLink(linkHref, LinkTypeDefault),
		IssueIndex: issueIndex,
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
	skip := 0 // length of node.Data passed over without a replacement, a new text node would be processed again
	for node != nil && node != next {
		start := len(content) - len(node.Data) + skip // node.Data is what is left of the content after the previous reference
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
		ref.RefLocation.Start += skip
		ref.RefLocation.End += skip
		if ref.ActionLocation != nil {
			ref.ActionLocation.Start += skip
			ref.ActionLocation.End += skip
		}

		var link *html.Node
		refText := node.Data[ref.RefLocation.Start:ref.RefLocation.End]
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
			// only the current repo is checked: checking another repo would reveal whether its private issues exist
			if ref.Owner == "" {
				if index, err := strconv.ParseInt(ref.Issue, 10, 64); err != nil || !ctx.RenderHelper.IsIssueIndexExisting(index) {
					skip = ref.RefLocation.End
					continue
				}
			}

			// Path determines the type of link that will be rendered. It's unknown at this point whether
			// the linked item is actually a PR or an issue. Luckily it's of no real consequence because
			// Gitea will redirect on click as appropriate.
			issueOwner := util.Iif(ref.Owner == "", ctx.RenderOptions.Metas["user"], ref.Owner)
			issueRepo := util.Iif(ref.Owner == "", ctx.RenderOptions.Metas["repo"], ref.Name)
			issuePath := util.Iif(ref.IsPull, "pulls", "issues")
			linkHref := fmt.Sprintf("/:root/%s/%s/%s/%s", issueOwner, issueRepo, issuePath, ref.Issue)

			// at the moment, only render the issue index in a full line (or simple line) as icon+title
			// otherwise it would be too noisy for "take #1 as an example" in a sentence
			if node.Parent.DataAtom == atom.Li && ref.RefLocation.Start < 20 && ref.RefLocation.End == len(node.Data) {
				link = createIssueLinkContentWithSummary(ctx, linkHref, ref)
			}
			if link == nil {
				link = createLink(ctx, linkHref, refText, "ref-issue")
			}
		}

		if ref.Action == references.XRefActionNone {
			replaceContent(node, ref.RefLocation.Start, ref.RefLocation.End, link)
			node = node.NextSibling.NextSibling
			skip = 0
			continue
		}

		// Decorate action keywords if actionable
		var keyword *html.Node
		if references.IsXrefActionable(ref, useExtTrackerLink) {
			keyword = createKeyword(ctx, node.Data[ref.ActionLocation.Start:ref.ActionLocation.End])
		} else {
			keyword = &html.Node{
				Type: html.TextNode,
				Data: node.Data[ref.ActionLocation.Start:ref.ActionLocation.End],
			}
		}
		spaces := &html.Node{
			Type: html.TextNode,
			Data: node.Data[ref.ActionLocation.End:ref.RefLocation.Start],
		}
		replaceContentList(node, ref.ActionLocation.Start, ref.RefLocation.End, []*html.Node{keyword, spaces, link})
		node = node.NextSibling.NextSibling.NextSibling.NextSibling
		skip = 0
	}
}
