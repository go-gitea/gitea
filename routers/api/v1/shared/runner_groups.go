// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package shared

import (
	gocontext "context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/httplib"
	"gitea.dev/modules/optional"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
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

func CreateRunnerGroup(ctx *context.APIContext) {
	// swagger:operation POST /orgs/{org}/actions/runner-groups organization orgCreateRunnerGroup
	// ---
	// summary: Create a runner group in an organization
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
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/CreateActionRunnerGroupOption"
	// responses:
	//   "201":
	//     "$ref": "#/responses/RunnerGroup"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation POST /admin/actions/runner-groups admin adminCreateRunnerGroup
	// ---
	// summary: Create a global runner group
	// consumes:
	// - application/json
	// produces:
	// - application/json
	// parameters:
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/CreateActionRunnerGroupOption"
	// responses:
	//   "201":
	//     "$ref": "#/responses/RunnerGroup"
	//   default:
	//     "$ref": "#/responses/error"
	ownerID := runnerGroupsOwnerID(ctx)
	form := web.GetForm[*api.CreateActionRunnerGroupOption](ctx)
	if !checkRunnersExist(ctx, ownerID, form.Runners) {
		return
	}
	group, err := db.WithTx2(ctx, func(ctx gocontext.Context) (*actions_model.ActionRunnerGroup, error) {
		group, err := actions_model.CreateRunnerGroup(ctx, ownerID, strings.TrimSpace(form.Name))
		if err != nil {
			return nil, err
		}
		return group, actions_model.UpdateRunnerGroup(ctx, group, form.Visibility == api.RunnerGroupVisibilityAll, form.SelectedRepositoryIDs, form.Runners, nil)
	})
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	audit.RecordScopedByID(ctx, ownerID, 0, audit.RunnerGroupAdd, "runner_group", group.Name)
	ctx.JSON(http.StatusCreated, convert.ToActionRunnerGroup(group, ownerID, runnerGroupsURL(ctx, ownerID)))
}

func EditRunnerGroup(ctx *context.APIContext) {
	// swagger:operation PATCH /orgs/{org}/actions/runner-groups/{runner_group_id} organization orgEditRunnerGroup
	// ---
	// summary: Edit a runner group of an organization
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
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/EditActionRunnerGroupOption"
	// responses:
	//   "200":
	//     "$ref": "#/responses/RunnerGroup"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation PATCH /admin/actions/runner-groups/{runner_group_id} admin adminEditRunnerGroup
	// ---
	// summary: Edit a global runner group
	// consumes:
	// - application/json
	// produces:
	// - application/json
	// parameters:
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/EditActionRunnerGroupOption"
	// responses:
	//   "200":
	//     "$ref": "#/responses/RunnerGroup"
	//   default:
	//     "$ref": "#/responses/error"
	group := getOwnedRunnerGroup(ctx)
	if group == nil {
		return
	}
	form := web.GetForm[*api.EditActionRunnerGroupOption](ctx)
	includesAll := form.Visibility == api.RunnerGroupVisibilityAll
	if form.Visibility != "" && includesAll != group.IncludesAllRepositories { // sending "selected" again keeps the selection
		if err := actions_model.UpdateRunnerGroup(ctx, group, includesAll, nil, nil, nil); err != nil {
			ctx.APIErrorAuto(err)
			return
		}
		audit.RecordScopedByID(ctx, group.OwnerID, 0, audit.RunnerGroupUpdate, "runner_group", group.Name)
	}
	ctx.JSON(http.StatusOK, convert.ToActionRunnerGroup(group, group.OwnerID, runnerGroupsURL(ctx, group.OwnerID)))
}

func DeleteRunnerGroup(ctx *context.APIContext) {
	// swagger:operation DELETE /orgs/{org}/actions/runner-groups/{runner_group_id} organization orgDeleteRunnerGroup
	// ---
	// summary: Delete a runner group of an organization
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation DELETE /admin/actions/runner-groups/{runner_group_id} admin adminDeleteRunnerGroup
	// ---
	// summary: Delete a global runner group
	// parameters:
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"
	group := getOwnedRunnerGroup(ctx)
	if group == nil {
		return
	}
	if err := actions_model.DeleteRunnerGroup(ctx, group); err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	audit.RecordScopedByID(ctx, group.OwnerID, 0, audit.RunnerGroupRemove, "runner_group", group.Name)
	ctx.Status(http.StatusNoContent)
}

func ListRunnerGroupRepositories(ctx *context.APIContext) {
	// swagger:operation GET /orgs/{org}/actions/runner-groups/{runner_group_id}/repositories organization getOrgRunnerGroupRepositories
	// ---
	// summary: List the selected repositories of a runner group of an organization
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
	//   description: id of the runner group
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
	//     "$ref": "#/responses/RunnerGroupRepositoryList"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation GET /admin/actions/runner-groups/{runner_group_id}/repositories admin getAdminRunnerGroupRepositories
	// ---
	// summary: List the selected repositories of a global runner group
	// produces:
	// - application/json
	// parameters:
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group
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
	//     "$ref": "#/responses/RunnerGroupRepositoryList"
	//   default:
	//     "$ref": "#/responses/error"
	group := getOwnedRunnerGroup(ctx)
	if group == nil {
		return
	}
	repos, total, err := actions_model.FindRunnerGroupRepos(ctx, group, utils.GetListOptions(ctx))
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	res := &api.ActionRunnerGroupRepositoriesResponse{TotalCount: total, Entries: make([]*api.Repository, len(repos))}
	for i, repo := range repos {
		permission, err := access_model.GetDoerRepoPermission(ctx, repo, ctx.Doer)
		if err != nil {
			ctx.APIErrorInternal(err)
			return
		}
		res.Entries[i] = convert.ToRepo(ctx, repo, permission)
	}
	ctx.SetTotalCountHeader(res.TotalCount)
	ctx.JSON(http.StatusOK, res)
}

func SetRunnerGroupRepositories(ctx *context.APIContext) {
	// swagger:operation PUT /orgs/{org}/actions/runner-groups/{runner_group_id}/repositories organization orgSetRunnerGroupRepositories
	// ---
	// summary: Replace the selected repositories of a runner group of an organization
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
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/SetActionRunnerGroupRepositoriesOption"
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation PUT /admin/actions/runner-groups/{runner_group_id}/repositories admin adminSetRunnerGroupRepositories
	// ---
	// summary: Replace the selected repositories of a global runner group
	// consumes:
	// - application/json
	// produces:
	// - application/json
	// parameters:
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/SetActionRunnerGroupRepositoriesOption"
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"
	group := getSelectedRunnerGroup(ctx)
	if group == nil {
		return
	}
	form := web.GetForm[*api.SetActionRunnerGroupRepositoriesOption](ctx)
	respondRunnerGroupChange(ctx, group, actions_model.UpdateRunnerGroup(ctx, group, false, form.SelectedRepositoryIDs, nil, nil))
}

func AddRunnerGroupRepository(ctx *context.APIContext) {
	// swagger:operation PUT /orgs/{org}/actions/runner-groups/{runner_group_id}/repositories/{repository_id} organization orgAddRunnerGroupRepository
	// ---
	// summary: Add a repository to the selected repositories of a runner group of an organization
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
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: repository_id
	//   in: path
	//   description: id of the repository
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation PUT /admin/actions/runner-groups/{runner_group_id}/repositories/{repository_id} admin adminAddRunnerGroupRepository
	// ---
	// summary: Add a repository to the selected repositories of a global runner group
	// produces:
	// - application/json
	// parameters:
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: repository_id
	//   in: path
	//   description: id of the repository
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"
	group := getSelectedRunnerGroup(ctx)
	if group == nil {
		return
	}
	respondRunnerGroupChange(ctx, group, actions_model.AddRunnerGroupRepo(ctx, group, ctx.PathParamInt64("repository_id")))
}

func RemoveRunnerGroupRepository(ctx *context.APIContext) {
	// swagger:operation DELETE /orgs/{org}/actions/runner-groups/{runner_group_id}/repositories/{repository_id} organization orgRemoveRunnerGroupRepository
	// ---
	// summary: Remove a repository from the selected repositories of a runner group of an organization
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
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: repository_id
	//   in: path
	//   description: id of the repository
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation DELETE /admin/actions/runner-groups/{runner_group_id}/repositories/{repository_id} admin adminRemoveRunnerGroupRepository
	// ---
	// summary: Remove a repository from the selected repositories of a global runner group
	// produces:
	// - application/json
	// parameters:
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: repository_id
	//   in: path
	//   description: id of the repository
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"
	group := getSelectedRunnerGroup(ctx)
	if group == nil {
		return
	}
	respondRunnerGroupChange(ctx, group, actions_model.RemoveRunnerGroupRepo(ctx, group, ctx.PathParamInt64("repository_id")))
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

func SetRunnerGroupRunners(ctx *context.APIContext) {
	// swagger:operation PUT /orgs/{org}/actions/runner-groups/{runner_group_id}/runners organization orgSetRunnerGroupRunners
	// ---
	// summary: Replace the runners of a runner group of an organization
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
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/SetActionRunnerGroupRunnersOption"
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation PUT /admin/actions/runner-groups/{runner_group_id}/runners admin adminSetRunnerGroupRunners
	// ---
	// summary: Replace the runners of a global runner group
	// consumes:
	// - application/json
	// produces:
	// - application/json
	// parameters:
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/SetActionRunnerGroupRunnersOption"
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"
	group := getOwnedRunnerGroup(ctx)
	if group == nil {
		return
	}
	form := web.GetForm[*api.SetActionRunnerGroupRunnersOption](ctx)
	if checkRunnersExist(ctx, group.OwnerID, form.Runners) {
		respondRunnerGroupChange(ctx, group, actions_model.SetRunnerGroupRunners(ctx, group, form.Runners))
	}
}

func AddRunnerGroupRunner(ctx *context.APIContext) {
	// swagger:operation PUT /orgs/{org}/actions/runner-groups/{runner_group_id}/runners/{runner_id} organization orgAddRunnerGroupRunner
	// ---
	// summary: Move a runner into a runner group of an organization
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
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: runner_id
	//   in: path
	//   description: id of the runner
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation PUT /admin/actions/runner-groups/{runner_group_id}/runners/{runner_id} admin adminAddRunnerGroupRunner
	// ---
	// summary: Move a runner into a global runner group
	// produces:
	// - application/json
	// parameters:
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: runner_id
	//   in: path
	//   description: id of the runner
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"
	group, runnerID := getOwnedRunnerGroup(ctx), ctx.PathParamInt64("runner_id")
	if group != nil && checkRunnersExist(ctx, group.OwnerID, []int64{runnerID}) {
		respondRunnerGroupChange(ctx, group, actions_model.AddRunnerGroupRunner(ctx, group, runnerID))
	}
}

func RemoveRunnerGroupRunner(ctx *context.APIContext) {
	// swagger:operation DELETE /orgs/{org}/actions/runner-groups/{runner_group_id}/runners/{runner_id} organization orgRemoveRunnerGroupRunner
	// ---
	// summary: Return a runner of a runner group of an organization to the default group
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
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: runner_id
	//   in: path
	//   description: id of the runner
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	// swagger:operation DELETE /admin/actions/runner-groups/{runner_group_id}/runners/{runner_id} admin adminRemoveRunnerGroupRunner
	// ---
	// summary: Return a runner of a global runner group to the default group
	// produces:
	// - application/json
	// parameters:
	// - name: runner_group_id
	//   in: path
	//   description: id of the runner group
	//   type: integer
	//   format: int64
	//   required: true
	// - name: runner_id
	//   in: path
	//   description: id of the runner
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"
	if group := getOwnedRunnerGroup(ctx); group != nil {
		respondRunnerGroupChange(ctx, group, actions_model.RemoveRunnerGroupRunner(ctx, group, ctx.PathParamInt64("runner_id")))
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
	group := getOwnedRunnerGroup(ctx)
	if group == nil {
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

// getOwnedRunnerGroup excludes the default and inherited groups, they can't be managed here
func getOwnedRunnerGroup(ctx *context.APIContext) *actions_model.ActionRunnerGroup {
	group, exists, err := db.Get[actions_model.ActionRunnerGroup](ctx, builder.Eq{"id": ctx.PathParamInt64("runner_group_id"), "owner_id": runnerGroupsOwnerID(ctx)})
	if err != nil {
		ctx.APIErrorInternal(err)
		return nil
	} else if !exists {
		ctx.APIErrorNotFound()
		return nil
	}
	return group
}

func getSelectedRunnerGroup(ctx *context.APIContext) *actions_model.ActionRunnerGroup {
	group := getOwnedRunnerGroup(ctx)
	if group != nil && group.IncludesAllRepositories {
		ctx.APIErrorAuto(util.NewInvalidArgumentErrorf("the runner group's visibility is not \"selected\""))
		return nil
	}
	return group
}

func checkRunnersExist(ctx *context.APIContext, ownerID int64, runnerIDs []int64) bool {
	for _, runnerID := range runnerIDs {
		if _, ok := getRunnerByID(ctx, ownerID, 0, runnerID); !ok {
			return false
		}
	}
	return true
}

func respondRunnerGroupChange(ctx *context.APIContext, group *actions_model.ActionRunnerGroup, err error) {
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	audit.RecordScopedByID(ctx, group.OwnerID, 0, audit.RunnerGroupUpdate, "runner_group", group.Name)
	ctx.Status(http.StatusNoContent)
}

func runnerGroupsURL(ctx *context.APIContext, ownerID int64) string {
	if ownerID == 0 {
		return httplib.GuessCurrentAppURL(ctx) + "api/v1/admin/actions/runner-groups"
	}
	return httplib.GuessCurrentAppURL(ctx) + "api/v1/orgs/" + url.PathEscape(ctx.Org.Organization.Name) + "/actions/runner-groups"
}
