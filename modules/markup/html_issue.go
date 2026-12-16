// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"fmt"
	"strconv"
	"strings"

	"gitea.dev/modules/httplib"
	"gitea.dev/modules/log"
	"gitea.dev/modules/references"
	"gitea.dev/modules/regexplru"
	"gitea.dev/modules/templates/vars"
	"gitea.dev/modules/translation"
	"gitea.dev/modules/util"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

type RenderIssueIconTitleOptions struct {
	OwnerName  string
	RepoName   string
	LinkHref   string
	IssueIndex int64
}

const (
	issuesSubPath = "/issues/"
	pullsSubPath  = "/pulls/"
)

// issueRepoAndSubPath takes the repository from the sub-path for "/owner/group/.../repo/issues/1", shown like its alias "owner/repo#1"
func issueRepoAndSubPath(repoName, subPath string) (string, string, bool) {
	// the last match, so that a grouped repository named "issues" or "pulls" is not taken for the issue path
	switch i := max(strings.LastIndex(subPath, issuesSubPath), strings.LastIndex(subPath, pullsSubPath)); {
	case i < 0:
		return "", "", false
	case i == 0:
		return repoName, subPath, true
	default:
		for _, page := range []string{"/src/", "/raw/", "/media/", "/wiki/", "/commit/", "/blob/"} {
			if strings.Contains(subPath[:i+1], page) { // a file under a repository page, not a grouped repository
				return "", "", false
			}
		}
		return subPath[strings.LastIndexByte(subPath[:i], '/')+1 : i], subPath[i:], true
	}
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
		ownerName := siteURL.OwnerName
		repoName, repoSubPath, ok := issueRepoAndSubPath(siteURL.RepoName, siteURL.RepoSubPath)
		if !ok {
			continue
		}
		isSameRepo := ownerName == ctx.RenderOptions.Metas["user"] && repoName == ctx.RenderOptions.Metas["repo"]

		// external trackers reference local pull requests as "!N", like merge messages
		_, hasExternalTracker := ctx.RenderOptions.Metas["externalTrackerLinkFormat"]
		text := util.Iif(isSameRepo && hasExternalTracker && strings.HasPrefix(repoSubPath, pullsSubPath), "!", "#") + node.Data[m[2]:m[3]]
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
			text = ownerName + "/" + repoName + text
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

	next := node.NextSibling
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
		refNumeric := references.FindRenderizableReferenceNumeric(node.Data, prOnly, crossLinkOnly)

		useExtTrackerLink := true
		switch ctx.RenderOptions.Metas["style"] {
		case "", IssueNameStyleNumeric:
			ref = refNumeric
			// when internal tracker is enabled, Numeric (#123) style should only be use for internal tracker
			useExtTrackerLink = !hasInternalTracker
		case IssueNameStyleAlphanumeric:
			ref = references.FindRenderizableReferenceAlphanumeric(node.Data)
		case IssueNameStyleRegexp:
			pattern, err := regexplru.UserCache().GetCompiled(ctx.RenderOptions.Metas["regexp"])
			if err != nil {
				return
			}
			ref = references.FindRenderizableReferenceRegexp(node.Data, pattern)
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

		var link *html.Node
		refText := node.Data[ref.RefLocation.Start:ref.RefLocation.End]
		if useExtTrackerLink && !ref.IsPull {
			ctx.RenderOptions.Metas["index"] = ref.Issue

			res, err := vars.ExpandCurlyBrace(ctx.RenderOptions.Metas["externalTrackerLinkFormat"], ctx.RenderOptions.Metas)
			if err != nil {
				// here we could just log the error and continue the rendering
				log.Error("unable to expand template vars for ref %s, err: %v", ref.Issue, err)
			}

			link = createLink(ctx, res, refText, "ref-issue ref-external-issue")
		} else {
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
	}
}
