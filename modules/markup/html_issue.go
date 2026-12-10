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
	metas := ctx.RenderOptions.Metas
	if metas == nil {
		return
	}

	_, hasExternalTracker := metas["externalTrackerLinkFormat"]
	style := metas["style"]
	isNumericStyle := style == "" || style == IssueNameStyleNumeric
	useExtTrackerLink := !isNumericStyle || (hasExternalTracker && metas["internalTrackerEnabled"] != "true")
	prOnly := hasExternalTracker && !isNumericStyle
	crossLinkOnly := metas["markupAllowShortIssuePattern"] != "true"

	var refFinder references.RenderizableReferenceFinder
	var findExternal func(string, int) *references.RenderizableReference
	switch style {
	case IssueNameStyleAlphanumeric:
		findExternal = refFinder.FindAlphanumeric
	case IssueNameStyleRegexp:
		if pattern, err := regexplru.UserCache().GetCompiled(metas["regexp"]); err == nil {
			findExternal = func(content string, start int) *references.RenderizableReference {
				return refFinder.FindRegexp(content, start, pattern)
			}
		}
	}

	next := node.NextSibling
	content := node.Data
	for node != nil && node != next {
		start := len(content) - len(node.Data)
		ref := refFinder.FindNumeric(content, start, prOnly, crossLinkOnly)
		if findExternal != nil {
			if external := findExternal(content, start); external != nil && (ref == nil || external.RefLocation.Start <= ref.RefLocation.Start) {
				ref = external
			}
		}

		if ref == nil {
			return
		}

		var link *html.Node
		refText := node.Data[ref.RefLocation.Start:ref.RefLocation.End]
		if useExtTrackerLink && !ref.IsPull {
			res, err := ExpandExternalTrackerLinkFormat(metas["externalTrackerLinkFormat"], metas["user"], metas["repo"], ref.Issue)
			if errors.Is(err, ErrRenderedContentTooLarge) {
				ctx.postProcessSize = internal.MaxRenderedContentSize() + 1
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
			issueOwner := util.Iif(ref.Owner == "", metas["user"], ref.Owner)
			issueRepo := util.Iif(ref.Owner == "", metas["repo"], ref.Name)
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

		if !references.IsXrefActionable(ref, useExtTrackerLink) {
			replaceContent(node, ref.RefLocation.Start, ref.RefLocation.End, link)
			node = node.NextSibling.NextSibling
			continue
		}

		keyword := createKeyword(ctx, node.Data[ref.ActionLocation.Start:ref.ActionLocation.End])
		spaces := &html.Node{
			Type: html.TextNode,
			Data: node.Data[ref.ActionLocation.End:ref.RefLocation.Start],
		}
		replaceContentList(node, ref.ActionLocation.Start, ref.RefLocation.End, []*html.Node{keyword, spaces, link})
		node = node.NextSibling.NextSibling.NextSibling.NextSibling
	}
}
