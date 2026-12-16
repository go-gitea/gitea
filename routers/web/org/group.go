// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"gitea.dev/models/db"
	"gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/container"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/structs"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/util"
	"gitea.dev/routers/web/shared/user"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
	"gitea.dev/services/namespace"
	org_service "gitea.dev/services/org"
)

const (
	tplGroupHome     templates.TplName = "org/group/home"
	tplGroupNew      templates.TplName = "org/group/new"
	tplGroupSettings templates.TplName = "org/group/settings"
)

// GroupCrumb is one group of the path shown above a group page
type GroupCrumb struct {
	Name string
	Link string
}

// GroupItem is a group in a list
type GroupItem struct {
	Group *organization.Group
	Link  string
}

type groupPage struct {
	Org       *organization.Organization
	Tree      *organization.GroupTree
	Visible   container.Set[int64]
	Group     *organization.Group // nil for the organization's top level
	CanManage bool
}

// groupLink returns the canonical link of a group, "/org/group/subgroup"
func groupLink(org *organization.Organization, tree *organization.GroupTree, groupID int64) string {
	var link strings.Builder
	link.WriteString(org.HomeLink())
	for _, g := range tree.Ancestors(groupID) {
		link.WriteString("/" + url.PathEscape(g.Name))
	}
	return link.String()
}

func (p *groupPage) visibleChildren(parentID int64) []GroupItem {
	var items []GroupItem
	for _, g := range p.Tree.Children(parentID) {
		if p.Visible.Contains(g.ID) {
			items = append(items, GroupItem{Group: g, Link: groupLink(p.Org, p.Tree, g.ID)})
		}
	}
	slices.SortFunc(items, func(a, b GroupItem) int { return strings.Compare(a.Group.LowerName, b.Group.LowerName) })
	return items
}

// loadGroupPage loads the organization's groups and the group of the "id" path parameter, if any.
// Groups the doer cannot see are not found, and stale paths through renamed groups redirect only after that check.
func loadGroupPage(ctx *context.Context, groupID int64) *groupPage {
	if ctx.Org.Organization == nil {
		ctx.NotFound() // the "/{username}/-" routes are shared with individual users
		return nil
	}
	org := ctx.Org.Organization
	tree, err := organization.LoadGroupTree(ctx, org.ID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil
	}
	visible, err := org_service.VisibleGroups(ctx, ctx.Doer, org, tree)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil
	}
	p := &groupPage{Org: org, Tree: tree, Visible: visible}
	if groupID != 0 {
		if p.Group = tree.Get(groupID); p.Group == nil || !visible.Contains(groupID) {
			ctx.NotFound()
			return nil
		}
		if m := namespace.MatchFromContext(ctx.Req.Context()); m != nil && m.ViaRedirect && ctx.Req.Method == http.MethodGet {
			redirect := groupLink(org, tree, groupID) + strings.TrimPrefix(ctx.Req.URL.EscapedPath(), m.Prefix)
			if ctx.Req.URL.RawQuery != "" {
				redirect += "?" + ctx.Req.URL.RawQuery
			}
			ctx.Redirect(redirect, http.StatusTemporaryRedirect)
			return nil
		}
	}
	if p.CanManage, err = org_service.CanDoerManageGroup(ctx, ctx.Doer, org, groupID); err != nil {
		ctx.ServerErrorAuto(err)
		return nil
	}

	crumbs := make([]GroupCrumb, 0, organization.GroupMaxDepth)
	for _, g := range tree.Ancestors(groupID) {
		crumbs = append(crumbs, GroupCrumb{Name: g.Name, Link: groupLink(org, tree, g.ID)})
	}
	ctx.Data["Group"] = p.Group
	ctx.Data["GroupCrumbs"] = crumbs
	ctx.Data["CanManageGroup"] = p.CanManage
	if p.Group != nil {
		ctx.Data["Title"] = p.Group.Name + " - " + org.DisplayName()
		ctx.Data["GroupLink"] = groupLink(org, tree, groupID)
		ctx.Data["GroupSettingsLink"] = org.HomeLink() + "/-/group/" + url.PathEscape(ctx.PathParam("id")) + "/settings"
		ctx.Data["NewSubgroupLink"] = org.HomeLink() + "/-/groups/new?parent=" + url.QueryEscape(ctx.PathParam("id"))
	}
	return p
}

// loadGroupPageFromPath loads the page of the group in the "/-/group/{id}" path, which must name a group, not the top level
func loadGroupPageFromPath(ctx *context.Context) *groupPage {
	id := ctx.PathParamInt64("id")
	if id <= 0 {
		ctx.NotFound()
		return nil
	}
	return loadGroupPage(ctx, id)
}

// GroupHome shows a group's subgroups and repositories
func GroupHome(ctx *context.Context) {
	p := loadGroupPageFromPath(ctx)
	if p == nil {
		return
	}
	if _, err := user.RenderUserOrgHeader(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["PageIsViewRepositories"] = true
	ctx.Data["Subgroups"] = p.visibleChildren(p.Group.ID)
	if ctx.Doer != nil {
		canCreateRepo := ctx.Doer.IsAdmin
		if !canCreateRepo {
			var err error
			if canCreateRepo, err = organization.CanCreateRepoInGroup(ctx, p.Org.ID, p.Group.ID, ctx.Doer.ID); err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
		}
		if canCreateRepo {
			ctx.Data["NewRepoLink"] = fmt.Sprintf("%s/repo/create?org=%d&group=%d", setting.AppSubURL, p.Org.ID, p.Group.ID)
		}
	}

	page := max(ctx.FormInt("page"), 1)
	repos, count, err := repo_model.SearchRepository(ctx, repo_model.SearchRepoOptions{
		ListOptions: db.ListOptions{PageSize: setting.UI.User.RepoPagingNum, Page: page},
		Actor:       ctx.Doer,
		OwnerID:     p.Org.ID,
		GroupID:     optional.Some(p.Group.ID),
		Private:     ctx.IsSigned,
		Collaborate: optional.Some(false),
		OrderBy:     db.SearchOrderByAlphabetically,
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Repos"] = repos
	ctx.Data["Total"] = count
	ctx.Data["Page"] = context.NewPagerBuilder(ctx).TotalCount(count).PerPageLimit(setting.UI.User.RepoPagingNum).CurPage(page).Build()
	ctx.HTML(http.StatusOK, tplGroupHome)
}

func groupParentFromForm(ctx *context.Context) (*groupPage, int64) {
	parentID := ctx.FormInt64("parent")
	p := loadGroupPage(ctx, parentID)
	if p == nil {
		return nil, 0
	}
	if !p.CanManage {
		ctx.NotFound()
		return nil, 0
	}
	return p, parentID
}

// NewGroup shows the form for a new group in the organization or in the "parent" group
func NewGroup(ctx *context.Context) {
	p, parentID := groupParentFromForm(ctx)
	if p == nil {
		return
	}
	if _, err := user.RenderUserOrgHeader(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Title"] = ctx.Tr("org.group.new")
	ctx.Data["ParentID"] = parentID
	ctx.Data["ParentIsPrivate"] = parentID != 0 && namespace.InPrivateGroup(p.Tree, parentID)
	ctx.HTML(http.StatusOK, tplGroupNew)
}

// NewGroupPost creates a group
func NewGroupPost(ctx *context.Context) {
	form := context.GetFetchActionForm[*forms.GroupForm](ctx)
	if ctx.Written() {
		return
	}
	p, parentID := groupParentFromForm(ctx)
	if p == nil {
		return
	}
	group, err := org_service.CreateGroupAs(ctx, ctx.Doer, p.Org, org_service.CreateGroupOptions{
		ParentID:    parentID,
		Name:        form.Name,
		Description: form.Description,
		Visibility:  groupVisibility(form.Private),
	})
	if err != nil {
		groupErrorJSON(ctx, err)
		return
	}
	tree, err := organization.LoadGroupTree(ctx, p.Org.ID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.JSONRedirect(groupLink(p.Org, tree, group.ID))
}

// GroupSettings shows the settings of a group
func GroupSettings(ctx *context.Context) {
	p := loadGroupPageFromPath(ctx)
	if p == nil {
		return
	}
	if !p.CanManage {
		ctx.NotFound()
		return
	}
	if _, err := user.RenderUserOrgHeader(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["PageIsViewRepositories"] = true
	ctx.Data["ParentPath"] = p.Tree.Path(p.Group.ParentID)
	ctx.Data["GroupSearchLink"] = p.Org.HomeLink() + "/-/groups/search?for=manage&exclude=" + url.QueryEscape(ctx.PathParam("id"))
	ctx.HTML(http.StatusOK, tplGroupSettings)
}

// GroupSettingsPost updates, moves or deletes a group, depending on the "action" form value
func GroupSettingsPost(ctx *context.Context) {
	p := loadGroupPageFromPath(ctx)
	if p == nil {
		return
	}
	if !p.CanManage {
		ctx.NotFound()
		return
	}
	group := p.Group
	switch ctx.FormString("action") {
	case "update":
		form := context.GetFetchActionForm[*forms.GroupForm](ctx)
		if ctx.Written() {
			return
		}
		err := org_service.UpdateGroupAs(ctx, ctx.Doer, p.Org, group, org_service.UpdateGroupOptions{
			Name:        optional.Some(form.Name),
			Description: optional.Some(form.Description),
			Visibility:  optional.Some(groupVisibility(form.Private)),
		})
		if err != nil {
			groupErrorJSON(ctx, err)
			return
		}
		ctx.Flash.Success(ctx.Tr("org.group.settings_updated"))
	case "move":
		newParentID := ctx.FormInt64("parent")
		if ok, err := org_service.CanDoerManageGroup(ctx, ctx.Doer, p.Org, group.ParentID); err != nil {
			ctx.ServerErrorAuto(err)
			return
		} else if !ok {
			ctx.JSONError(ctx.Tr("org.group.move_not_allowed"))
			return
		}
		if ok, err := org_service.CanDoerManageGroup(ctx, ctx.Doer, p.Org, newParentID); err != nil {
			ctx.ServerErrorAuto(err)
			return
		} else if !ok || newParentID != 0 && !p.Visible.Contains(newParentID) {
			ctx.JSONError(ctx.Tr("org.group.move_not_allowed"))
			return
		}
		if err := org_service.MoveGroupAs(ctx, ctx.Doer, p.Org, group, newParentID); errors.Is(err, org_service.ErrGroupNotAllowed) {
			ctx.JSONError(ctx.Tr("org.group.move_not_allowed"))
			return
		} else if err != nil {
			groupErrorJSON(ctx, err)
			return
		}
		ctx.Flash.Success(ctx.Tr("org.group.moved"))
	case "delete":
		if err := org_service.DeleteGroupAs(ctx, ctx.Doer, p.Org, group); err != nil {
			groupErrorJSON(ctx, err)
			return
		}
		ctx.Flash.Success(ctx.Tr("org.group.deleted"))
		parentLink := p.Org.HomeLink()
		if group.ParentID != 0 {
			parentLink = groupLink(p.Org, p.Tree, group.ParentID)
		}
		ctx.JSONRedirect(parentLink)
		return
	default:
		ctx.NotFound()
		return
	}
	ctx.JSONRedirect(p.Org.HomeLink() + "/-/group/" + url.PathEscape(ctx.PathParam("id")) + "/settings")
}

// SearchGroups returns the visible groups whose path contains the "q" keyword, for group pickers.
// "for=manage" only returns groups the doer can manage, "for=create-repo" those the doer can create repositories in,
// and "exclude" leaves out a group with its subgroups.
func SearchGroups(ctx *context.Context) {
	p := loadGroupPage(ctx, 0)
	if p == nil {
		return
	}
	keyword := strings.ToLower(ctx.FormTrim("q"))
	excludeID := ctx.FormInt64("exclude")
	excluded := map[int64]bool{}
	if excludeID != 0 {
		excluded[excludeID] = true
		for _, id := range p.Tree.Descendants(excludeID) {
			excluded[id] = true
		}
	}
	type result struct {
		ID       int64  `json:"id"`
		FullPath string `json:"full_path"`
	}
	purpose := ctx.FormString("for")
	var coverage *organization.GroupCoverage // loaded once, as a picker may check every group
	allowed := func(groupID int64) (bool, error) {
		switch {
		case purpose == "manage" && (groupID == 0 || user_model.DoerIsSiteAdminFullAccess(ctx.Doer)):
			return org_service.CanDoerManageGroup(ctx, ctx.Doer, p.Org, groupID)
		case purpose == "manage" && !user_model.DoerCanViewPrivate(ctx.Doer):
			return false, nil
		case purpose == "create-repo" && ctx.Doer == nil:
			return false, nil
		case purpose == "create-repo" && ctx.Doer.IsAdmin:
			return true, nil
		case purpose == "create-repo" && groupID == 0:
			return organization.CanCreateRepoInGroup(ctx, p.Org.ID, 0, ctx.Doer.ID)
		case purpose != "manage" && purpose != "create-repo":
			return true, nil
		}
		if coverage == nil {
			var err error
			if coverage, err = organization.LoadGroupCoverage(ctx, p.Org.ID, ctx.Doer.ID, p.Tree); err != nil {
				return false, err
			}
		}
		return util.Iif(purpose == "manage", coverage.CanManage(groupID), coverage.CanCreateRepoIn(groupID)), nil
	}
	results := make([]result, 0, 20)
	if purpose != "" && keyword == "" {
		if ok, err := allowed(0); err != nil {
			ctx.ServerErrorAuto(err)
			return
		} else if ok {
			results = append(results, result{ID: 0, FullPath: ""}) // the organization's top level
		}
	}
	groups := p.Tree.Groups()
	slices.SortFunc(groups, func(a, b *organization.Group) int { return strings.Compare(p.Tree.Path(a.ID), p.Tree.Path(b.ID)) })
	for _, g := range groups {
		fullPath := p.Tree.Path(g.ID)
		if !p.Visible.Contains(g.ID) || excluded[g.ID] || !strings.Contains(strings.ToLower(fullPath), keyword) {
			continue
		}
		if ok, err := allowed(g.ID); err != nil {
			ctx.ServerErrorAuto(err)
			return
		} else if !ok {
			continue
		}
		results = append(results, result{ID: g.ID, FullPath: fullPath})
		if len(results) == cap(results) {
			break
		}
	}
	ctx.JSON(http.StatusOK, results)
}

func groupVisibility(private bool) structs.VisibleType {
	if private {
		return structs.VisibleTypePrivate
	}
	return structs.VisibleTypePublic
}

func groupErrorJSON(ctx *context.Context, err error) {
	msgs := []struct {
		err error
		key string
	}{
		{org_service.ErrGroupTooDeep, "org.group.too_deep"},
		{org_service.ErrGroupCycle, "org.group.move_cycle"},
		{org_service.ErrGroupNotEmpty, "org.group.not_empty"},
		{org_service.ErrGroupPublicChild, "org.group.public_in_private"},
		{namespace.ErrPrivateGroup, "org.group.private_has_public"},
	}
	for _, m := range msgs {
		if errors.Is(err, m.err) {
			ctx.JSONError(ctx.Tr(m.key))
			return
		}
	}
	switch {
	case errors.Is(err, org_service.ErrGroupNotAllowed): // the doer lost the group while waiting, as when it was never theirs
		ctx.NotFound()
	case namespace.IsErrNameTaken(err):
		ctx.JSONError(ctx.Tr("org.group.name_taken"))
	case db.IsErrNameReserved(err), db.IsErrNamePatternNotAllowed(err), db.IsErrNameCharsNotAllowed(err), errors.Is(err, util.ErrInvalidArgument):
		ctx.JSONError(ctx.Tr("org.group.name_invalid"))
	default:
		ctx.ServerErrorAuto(err)
	}
}
