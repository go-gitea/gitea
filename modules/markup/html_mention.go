// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"fmt"
	"net/url"
	"strings"
	"sync"

	"gitea.dev/modules/references"
	"gitea.dev/modules/reqctx"
	"gitea.dev/modules/util"

	"golang.org/x/net/html"
)

type mentionLookups struct {
	mu      sync.Mutex
	results map[string]bool
}

type mentionLookupsKey struct{}

var mentionLookupsInitMu sync.Mutex

func isUsernameMentionable(ctx *RenderContext, username string) bool {
	if DefaultRenderHelperFuncs == nil {
		return false
	}
	if ctx.mentionLookups == nil {
		ctx.mentionLookups = &mentionLookups{results: make(map[string]bool)}
		if store := reqctx.GetRequestDataStore(ctx); store != nil {
			mentionLookupsInitMu.Lock()
			if shared, ok := store.GetContextValue(mentionLookupsKey{}).(*mentionLookups); ok {
				ctx.mentionLookups = shared
			} else {
				store.SetContextValue(mentionLookupsKey{}, ctx.mentionLookups)
			}
			mentionLookupsInitMu.Unlock()
		}
	}
	lookups := ctx.mentionLookups
	lookups.mu.Lock()
	defer lookups.mu.Unlock()
	lowerName := strings.ToLower(username)
	mentionable, ok := lookups.results[lowerName]
	if !ok && len(lookups.results) < 500 {
		mentionable = DefaultRenderHelperFuncs.IsUsernameMentionable(ctx, username)
		lookups.results[lowerName] = mentionable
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
