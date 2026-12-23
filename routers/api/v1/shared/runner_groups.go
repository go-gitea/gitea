// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package shared

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/httplib"
	"gitea.dev/modules/optional"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/routers/api/v1/utils"
	"gitea.dev/services/audit"
	"gitea.dev/services/context"
	"gitea.dev/services/convert"

	"xorm.io/builder"
)

func ListRunnerGroups(ctx *context.APIContext) {
	// swagger:operation GET /orgs/{org}/actions/runner-groups organization getOrgRunnerGroups
	// ---
	// summary: List the runner groups an organization can use, including inherited global groups
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: visible_to_repository
	//   in: query
	//   description: only return the groups that can run jobs of this repository of the organization
	//   type: string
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
	//     "$ref": "#/responses/RunnerGroupList"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation GET /admin/actions/runner-groups admin getAdminRunnerGroups
	// ---
	// summary: List the global runner groups
	// produces:
	// - application/json
	// parameters:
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
	//     "$ref": "#/responses/RunnerGroupList"
	//   default:
	//     "$ref": "#/responses/error"
	ownerID := runnerGroupsOwnerID(ctx)
	var repoID int64
	if name := ctx.FormString("visible_to_repository"); name != "" && ownerID != 0 {
		repo, err := repo_model.GetRepositoryByName(ctx, ownerID, name)
		if err != nil {
			ctx.APIErrorAuto(err)
			return
		}
		repoID = repo.ID
	}
	groups, err := actions_model.FindVisibleRunnerGroups(ctx, ownerID, repoID, 0)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	groups = slices.Insert(groups, 0, defaultRunnerGroup(ownerID))
	listOptions := utils.GetListOptions(ctx)
	page := util.PaginateSlice(groups, listOptions.Page, listOptions.PageSize)
	res := &api.ActionRunnerGroupsResponse{TotalCount: int64(len(groups)), Entries: make([]*api.ActionRunnerGroup, len(page))}
	for i, group := range page {
		res.Entries[i] = convert.ToActionRunnerGroup(group, ownerID, runnerGroupsURL(ctx, ownerID))
	}
	ctx.SetTotalCountHeader(res.TotalCount)
	ctx.JSON(http.StatusOK, res)
}

func GetRunnerGroup(ctx *context.APIContext) {
	// swagger:operation GET /orgs/{org}/actions/runner-groups/{runner_group_id} organization getOrgRunnerGroup
	// ---
	// summary: Get a runner group an organization can use
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group, 0 for the default group of ungrouped runners
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/RunnerGroup"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation GET /admin/actions/runner-groups/{runner_group_id} admin getAdminRunnerGroup
	// ---
	// summary: Get a global runner group
	// produces:
	// - application/json
	// parameters:
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group, 0 for the default group of ungrouped runners
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/RunnerGroup"
	//   default:
	//     "$ref": "#/responses/error"
	ownerID := runnerGroupsOwnerID(ctx)
	if group := getVisibleRunnerGroup(ctx, ownerID); group != nil {
		ctx.JSON(http.StatusOK, convert.ToActionRunnerGroup(group, ownerID, runnerGroupsURL(ctx, ownerID)))
	}
}

func ListRunnerGroupRunners(ctx *context.APIContext) {
	// swagger:operation GET /orgs/{org}/actions/runner-groups/{runner_group_id}/runners organization getOrgRunnerGroupRunners
	// ---
	// summary: List the runners in a runner group an organization can use
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group, 0 for the default group of ungrouped runners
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
	//     "$ref": "#/responses/RunnerList"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation GET /admin/actions/runner-groups/{runner_group_id}/runners admin getAdminRunnerGroupRunners
	// ---
	// summary: List the runners in a global runner group
	// produces:
	// - application/json
	// parameters:
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group, 0 for the default group of ungrouped runners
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
	//     "$ref": "#/responses/RunnerList"
	//   default:
	//     "$ref": "#/responses/error"
	ownerID := runnerGroupsOwnerID(ctx)
	if group := getVisibleRunnerGroup(ctx, ownerID); group != nil {
		listRunners(ctx, &actions_model.FindRunnerOptions{
			OwnerID:       ownerID,
			WithAvailable: true,
			GlobalOnly:    ownerID == 0,
			GroupID:       optional.Some(group.ID),
			ListOptions:   utils.GetListOptions(ctx),
		})
	}
}

func CreateRunnerGroupRegistrationToken(ctx *context.APIContext) {
	// swagger:operation POST /orgs/{org}/actions/runner-groups/{runner_group_id}/registration-token organization orgCreateRunnerGroupRegistrationToken
	// ---
	// summary: Get the token registering runners into a runner group of an organization
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group, 0 for the default group of ungrouped runners
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/RegistrationToken"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation POST /admin/actions/runner-groups/{runner_group_id}/registration-token admin adminCreateRunnerGroupRegistrationToken
	// ---
	// summary: Get the token registering runners into a global runner group
	// produces:
	// - application/json
	// parameters:
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group, 0 for the default group of ungrouped runners
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/RegistrationToken"
	//   default:
	//     "$ref": "#/responses/error"
	ownerID := runnerGroupsOwnerID(ctx)
	groupID, ok := runnerGroupIDParam(ctx)
	if !ok {
		return
	}
	if groupID == 0 {
		GetRegistrationToken(ctx, ownerID, 0)
		return
	}
	// not FindVisibleRunnerGroups, an organization must not register runners into an inherited global group
	group, exists, err := db.Get[actions_model.ActionRunnerGroup](ctx, builder.Eq{"id": groupID, "owner_id": ownerID})
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	} else if !exists {
		ctx.APIErrorNotFound()
		return
	}
	token, err := actions_model.GetOrCreateActiveRunnerGroupToken(ctx, group)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	audit.RecordScopedByID(ctx, ownerID, 0, audit.RunnerGroupToken, "runner_group", group.Name)
	ctx.JSON(http.StatusOK, RegistrationToken{Token: token.Token})
}

// runnerGroupsOwnerID is 0 on the admin routes, which list the global groups
func runnerGroupsOwnerID(ctx *context.APIContext) int64 {
	if ctx.Org.Organization != nil {
		return ctx.Org.Organization.ID
	}
	return 0
}

// defaultRunnerGroup holds the ungrouped runners
func defaultRunnerGroup(ownerID int64) *actions_model.ActionRunnerGroup {
	return &actions_model.ActionRunnerGroup{OwnerID: ownerID, Name: "Default", IncludesAllRepositories: true}
}

// runnerGroupIDParam responds 404 to an invalid ID, which PathParamInt64 would turn into 0, the default group
func runnerGroupIDParam(ctx *context.APIContext) (int64, bool) {
	groupID, err := strconv.ParseInt(ctx.PathParam("runner_group_id"), 10, 64)
	if err != nil {
		ctx.APIErrorNotFound()
	}
	return groupID, err == nil
}

func getVisibleRunnerGroup(ctx *context.APIContext, ownerID int64) *actions_model.ActionRunnerGroup {
	groupID, ok := runnerGroupIDParam(ctx)
	if !ok {
		return nil
	}
	if groupID == 0 {
		return defaultRunnerGroup(ownerID)
	}
	groups, err := actions_model.FindVisibleRunnerGroups(ctx, ownerID, 0, groupID)
	if err != nil {
		ctx.APIErrorInternal(err)
		return nil
	}
	if len(groups) == 0 {
		ctx.APIErrorNotFound()
		return nil
	}
	return groups[0]
}

func runnerGroupsURL(ctx *context.APIContext, ownerID int64) string {
	if ownerID == 0 {
		return httplib.GuessCurrentAppURL(ctx) + "api/v1/admin/actions/runner-groups"
	}
	return httplib.GuessCurrentAppURL(ctx) + "api/v1/orgs/" + url.PathEscape(ctx.Org.Organization.Name) + "/actions/runner-groups"
}
