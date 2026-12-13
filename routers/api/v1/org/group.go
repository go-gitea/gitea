// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"gitea.dev/models/organization"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/container"
	"gitea.dev/modules/optional"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/web"
	"gitea.dev/routers/api/v1/utils"
	"gitea.dev/services/context"
	"gitea.dev/services/convert"
	"gitea.dev/services/namespace"
	org_service "gitea.dev/services/org"
)

type apiGroups struct {
	tree    *organization.GroupTree
	visible container.Set[int64]
}

// loadAPIGroups loads the organization's groups that the doer can see; a group of the "id" path parameter must be one of them
func loadAPIGroups(ctx *context.APIContext, withGroup bool) (*apiGroups, *organization.Group) {
	org := ctx.Org.Organization
	tree, err := organization.LoadGroupTree(ctx, org.ID)
	if err != nil {
		ctx.APIErrorInternal(err)
		return nil, nil
	}
	visible, err := org_service.VisibleGroups(ctx, ctx.Doer, org, tree)
	if err != nil {
		ctx.APIErrorInternal(err)
		return nil, nil
	}
	groups := &apiGroups{tree: tree, visible: visible}
	if !withGroup {
		return groups, nil
	}
	group := tree.Get(ctx.PathParamInt64("id"))
	if group == nil || !visible.Contains(group.ID) {
		ctx.APIErrorNotFound()
		return nil, nil
	}
	return groups, group
}

func requireManageGroup(ctx *context.APIContext, groupID int64) bool {
	ok, err := org_service.CanDoerManageGroup(ctx, ctx.Doer, ctx.Org.Organization, groupID)
	if err != nil {
		ctx.APIErrorInternal(err)
		return false
	} else if !ok {
		ctx.APIError(http.StatusForbidden, "you cannot manage this group")
		return false
	}
	return true
}

func (g *apiGroups) writeChildren(ctx *context.APIContext, parentID int64) {
	children := slices.DeleteFunc(slices.Clone(g.tree.Children(parentID)), func(c *organization.Group) bool { return !g.visible.Contains(c.ID) })
	slices.SortFunc(children, func(a, b *organization.Group) int { return strings.Compare(a.LowerName, b.LowerName) })
	opts := utils.GetListOptions(ctx)
	start, end := min(opts.PageSize*(opts.Page-1), len(children)), min(opts.PageSize*opts.Page, len(children))
	result := make([]*api.OrgGroup, 0, end-start)
	for _, c := range children[start:end] {
		result = append(result, convert.ToOrgGroup(ctx, ctx.Org.Organization, g.tree, c))
	}
	ctx.SetLinkHeader(int64(len(children)), opts.PageSize)
	ctx.SetTotalCountHeader(int64(len(children)))
	ctx.JSON(http.StatusOK, result)
}

func groupVisibility(v api.GroupVisibility) api.VisibleType {
	if v == api.GroupVisibilityPrivate {
		return api.VisibleTypePrivate
	}
	return api.VisibleTypePublic
}

func groupAPIError(ctx *context.APIContext, err error) {
	switch {
	case namespace.IsErrNameTaken(err):
		ctx.APIError(http.StatusConflict, err.Error())
	case organization.IsErrGroupNotExist(err):
		ctx.APIError(http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, org_service.ErrGroupNotEmpty):
		ctx.APIError(http.StatusConflict, err.Error())
	default:
		ctx.APIErrorAuto(err)
	}
}

// ListGroups lists the organization's top-level groups
func ListGroups(ctx *context.APIContext) {
	// swagger:operation GET /orgs/{org}/groups organization orgListGroups
	// ---
	// summary: List an organization's top-level groups
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: page
	//   in: query
	//   description: page number of results to return (1-based)
	//   type: integer
	// - name: limit
	//   in: query
	//   description: page size of results
	//   type: integer
	// responses:
	//   "200":
	//     "$ref": "#/responses/OrgGroupList"
	//   default:
	//     "$ref": "#/responses/error"
	if groups, _ := loadAPIGroups(ctx, false); groups != nil {
		groups.writeChildren(ctx, 0)
	}
}

// ListSubgroups lists the subgroups of a group
func ListSubgroups(ctx *context.APIContext) {
	// swagger:operation GET /orgs/{org}/groups/{id}/groups organization orgListSubgroups
	// ---
	// summary: List the subgroups of a group
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: page
	//   in: query
	//   description: page number of results to return (1-based)
	//   type: integer
	// - name: limit
	//   in: query
	//   description: page size of results
	//   type: integer
	// responses:
	//   "200":
	//     "$ref": "#/responses/OrgGroupList"
	//   default:
	//     "$ref": "#/responses/error"
	if groups, group := loadAPIGroups(ctx, true); group != nil {
		groups.writeChildren(ctx, group.ID)
	}
}

// GetGroup returns a group
func GetGroup(ctx *context.APIContext) {
	// swagger:operation GET /orgs/{org}/groups/{id} organization orgGetGroup
	// ---
	// summary: Get a group
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the group
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/OrgGroup"
	//   default:
	//     "$ref": "#/responses/error"
	if groups, group := loadAPIGroups(ctx, true); group != nil {
		ctx.JSON(http.StatusOK, convert.ToOrgGroup(ctx, ctx.Org.Organization, groups.tree, group))
	}
}

// CreateGroup creates a group
func CreateGroup(ctx *context.APIContext) {
	// swagger:operation POST /orgs/{org}/groups organization orgCreateGroup
	// ---
	// summary: Create a group
	// consumes:
	// - application/json
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: body
	//   in: body
	//   schema:
	//     "$ref": "#/definitions/CreateOrgGroupOption"
	// responses:
	//   "201":
	//     "$ref": "#/responses/OrgGroup"
	//   default:
	//     "$ref": "#/responses/error"
	form := web.GetForm[*api.CreateOrgGroupOption](ctx)
	groups, _ := loadAPIGroups(ctx, false)
	if groups == nil {
		return
	}
	if form.ParentID != 0 && !groups.visible.Contains(form.ParentID) {
		ctx.APIError(http.StatusUnprocessableEntity, "parent group does not exist")
		return
	}
	if !requireManageGroup(ctx, form.ParentID) {
		return
	}
	group, err := org_service.CreateGroupAs(ctx, ctx.Doer, ctx.Org.Organization, org_service.CreateGroupOptions{
		ParentID:    form.ParentID,
		Name:        form.Name,
		Description: form.Description,
		Visibility:  groupVisibility(form.Visibility),
	})
	if err != nil {
		groupAPIError(ctx, err)
		return
	}
	writeReloadedGroup(ctx, http.StatusCreated, group.ID)
}

// EditGroup updates or moves a group
func EditGroup(ctx *context.APIContext) {
	// swagger:operation PATCH /orgs/{org}/groups/{id} organization orgEditGroup
	// ---
	// summary: Edit or move a group
	// consumes:
	// - application/json
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   schema:
	//     "$ref": "#/definitions/EditOrgGroupOption"
	// responses:
	//   "200":
	//     "$ref": "#/responses/OrgGroup"
	//   default:
	//     "$ref": "#/responses/error"
	form := web.GetForm[*api.EditOrgGroupOption](ctx)
	groups, group := loadAPIGroups(ctx, true)
	if group == nil || !requireManageGroup(ctx, group.ID) {
		return
	}
	move := form.ParentID != nil && *form.ParentID != group.ParentID
	if move { // checked before anything changes
		if *form.ParentID != 0 && !groups.visible.Contains(*form.ParentID) {
			ctx.APIError(http.StatusUnprocessableEntity, "parent group does not exist")
			return
		}
		if !requireManageGroup(ctx, group.ParentID) || !requireManageGroup(ctx, *form.ParentID) {
			return
		}
		if groups.tree.WouldCycle(group.ID, *form.ParentID) || groups.tree.Depth(*form.ParentID)+groups.tree.Height(group.ID) > organization.GroupMaxDepth {
			ctx.APIError(http.StatusUnprocessableEntity, "the group cannot be moved there")
			return
		}
	}
	parentID := group.ParentID
	if move {
		parentID = *form.ParentID
	}
	public := !group.IsPrivate()
	if form.Visibility != nil {
		public = *form.Visibility == api.GroupVisibilityPublic
	}
	if public && namespace.InPrivateGroup(groups.tree, parentID) {
		ctx.APIError(http.StatusUnprocessableEntity, org_service.ErrGroupPublicChild.Error())
		return
	}
	opts := org_service.UpdateGroupOptions{Name: optional.FromPtr(form.Name), Description: optional.FromPtr(form.Description)}
	if form.Visibility != nil {
		opts.Visibility = optional.Some(groupVisibility(*form.Visibility))
	}
	if err := org_service.UpdateGroupAs(ctx, ctx.Doer, ctx.Org.Organization, group, opts); err != nil {
		groupAPIError(ctx, err)
		return
	}
	if move {
		if err := org_service.MoveGroupAs(ctx, ctx.Doer, ctx.Org.Organization, group, *form.ParentID); err != nil {
			groupAPIError(ctx, err)
			return
		}
	}
	writeReloadedGroup(ctx, http.StatusOK, group.ID)
}

// DeleteGroup deletes an empty group
func DeleteGroup(ctx *context.APIContext) {
	// swagger:operation DELETE /orgs/{org}/groups/{id} organization orgDeleteGroup
	// ---
	// summary: Delete an empty group
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the group
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"
	_, group := loadAPIGroups(ctx, true)
	if group == nil || !requireManageGroup(ctx, group.ID) {
		return
	}
	if err := org_service.DeleteGroupAs(ctx, ctx.Doer, ctx.Org.Organization, group); err != nil {
		groupAPIError(ctx, err)
		return
	}
	ctx.Status(http.StatusNoContent)
}

// ListGroupRepos lists the repositories directly in a group
func ListGroupRepos(ctx *context.APIContext) {
	// swagger:operation GET /orgs/{org}/groups/{id}/repos organization orgListGroupRepos
	// ---
	// summary: List the repositories directly in a group
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: page
	//   in: query
	//   description: page number of results to return (1-based)
	//   type: integer
	// - name: limit
	//   in: query
	//   description: page size of results
	//   type: integer
	// responses:
	//   "200":
	//     "$ref": "#/responses/RepositoryList"
	//   default:
	//     "$ref": "#/responses/error"
	_, group := loadAPIGroups(ctx, true)
	if group == nil {
		return
	}
	opts := utils.GetListOptions(ctx)
	repos, count, err := repo_model.SearchRepository(ctx, repo_model.SearchRepoOptions{
		ListOptions: opts,
		Actor:       ctx.Doer,
		OwnerID:     ctx.Org.Organization.ID,
		GroupID:     optional.Some(group.ID),
		Private:     ctx.IsSigned,
		Collaborate: optional.Some(false),
		OrderBy:     "id ASC",
	})
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	if err := repos.LoadAttributes(ctx); err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	apiRepos := make([]*api.Repository, 0, len(repos))
	for _, repo := range repos {
		permission, err := access_model.GetDoerRepoPermission(ctx, repo, ctx.Doer)
		if err != nil {
			ctx.APIErrorInternal(err)
			return
		}
		apiRepos = append(apiRepos, convert.ToRepo(ctx, repo, permission))
	}
	ctx.SetLinkHeader(count, opts.PageSize)
	ctx.SetTotalCountHeader(count)
	ctx.JSON(http.StatusOK, apiRepos)
}

// writeReloadedGroup answers from a fresh tree, since the change may have moved the group or another request deleted it meanwhile
func writeReloadedGroup(ctx *context.APIContext, status int, groupID int64) {
	tree, err := organization.LoadGroupTree(ctx, ctx.Org.Organization.ID)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	group := tree.Get(groupID)
	if group == nil {
		ctx.APIErrorNotFound()
		return
	}
	ctx.JSON(status, convert.ToOrgGroup(ctx, ctx.Org.Organization, tree, group))
}
