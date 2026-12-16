// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package convert

import (
	"context"
	"net/url"
	"strings"

	"gitea.dev/models/organization"
	"gitea.dev/modules/httplib"
	api "gitea.dev/modules/structs"
)

// ToOrgGroup converts a group of the tree to api.OrgGroup
func ToOrgGroup(ctx context.Context, org *organization.Organization, tree *organization.GroupTree, g *organization.Group) *api.OrgGroup {
	var link strings.Builder
	link.WriteString(org.HomeLink())
	for _, a := range tree.Ancestors(g.ID) {
		link.WriteString("/" + url.PathEscape(a.Name))
	}
	visibility := api.GroupVisibilityPublic
	if g.IsPrivate() {
		visibility = api.GroupVisibilityPrivate
	}
	return &api.OrgGroup{
		ID:          g.ID,
		ParentID:    g.ParentID,
		Name:        g.Name,
		FullPath:    tree.Path(g.ID),
		Description: g.Description,
		Visibility:  visibility,
		HTMLURL:     httplib.MakeAbsoluteURL(ctx, link.String()),
	}
}
