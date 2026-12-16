// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"fmt"
	"net/url"
	"strings"

	"gitea.dev/modules/references"
	"gitea.dev/modules/reqctx"
	"gitea.dev/modules/util"

	"golang.org/x/net/html"
)

// maxMentionLookups is how many distinct usernames are looked up per request, each one is a database query.
// 500 allows 100 comments to mention five new users each, further mentions are not linked.
const maxMentionLookups = 500

type mentionLookupsKey struct{}

func isUsernameMentionable(ctx *RenderContext, username string) bool {
	if DefaultRenderHelperFuncs == nil {
		return false
	}
	if ctx.mentionLookups == nil {
		ctx.mentionLookups = make(map[string]bool)
		// a page renders its comments one after another, they share the lookups of the request
		if store := reqctx.GetRequestDataStore(ctx); store != nil {
			if shared, ok := store.GetContextValue(mentionLookupsKey{}).(map[string]bool); ok {
				ctx.mentionLookups = shared
			} else {
				store.SetContextValue(mentionLookupsKey{}, ctx.mentionLookups)
			}
		}
	}
	lowerName := strings.ToLower(username)
	mentionable, ok := ctx.mentionLookups[lowerName]
	if !ok && len(ctx.mentionLookups) < maxMentionLookups {
		mentionable = DefaultRenderHelperFuncs.IsUsernameMentionable(ctx, username)
		ctx.mentionLookups[lowerName] = mentionable
	}
	return mentionable
}

func mentionProcessor(ctx *RenderContext, node *html.Node) {
	start := 0
	nodeStop := node.NextSibling
	for node != nodeStop {
		found, loc := references.FindFirstMentionBytes(util.UnsafeStringToBytes(node.Data[start:]))
		if !found {
			node = node.NextSibling
			start = 0
			continue
		}
		loc.Start += start
		loc.End += start
		mention := node.Data[loc.Start:loc.End]
		orgLowerTeams, checkOrgTeams := ctx.RenderOptions.Metas["teams"] // in format ",team1,team2,...,team-n,", always lowercase

		if checkOrgTeams && strings.Contains(mention, "/") {
			mentionOrg, teamName, _ := strings.Cut(mention, "/")
			orgName := mentionOrg[1:] // remove the '@' prefix
			if strings.EqualFold(orgName, ctx.RenderOptions.Metas["org"]) && strings.Contains(orgLowerTeams, ","+strings.ToLower(teamName)+",") {
				link := fmt.Sprintf("/:root/org/%s/teams/%s", url.PathEscape(orgName), url.PathEscape(teamName))
				replaceContent(node, loc.Start, loc.End, createLink(ctx, link, mention, "" /*mention*/))
				node = node.NextSibling.NextSibling
				start = 0
				continue
			}
			start = loc.End
			continue
		}
		mentionedUsername := mention[1:]

		if isUsernameMentionable(ctx, mentionedUsername) {
			link := "/:root/" + url.PathEscape(mentionedUsername)
			isCurrentUser := DefaultRenderHelperFuncs.IsCurrentUsername != nil && DefaultRenderHelperFuncs.IsCurrentUsername(ctx, mentionedUsername)
			replaceContent(node, loc.Start, loc.End, createLink(ctx, link, mention, "user-mention"+util.Iif(isCurrentUser, " current-user", "")))
			node = node.NextSibling.NextSibling
			start = 0
		} else {
			start = loc.End
		}
	}
}
