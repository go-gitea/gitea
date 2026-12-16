// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"net/http"
	"slices"

	"gitea.dev/models/organization"
	api "gitea.dev/modules/structs"
	"gitea.dev/services/context"
	"gitea.dev/services/convert"
	org_service "gitea.dev/services/org"
)

// ListTeamGroups lists the groups a team is scoped to
func ListTeamGroups(ctx *context.APIContext) {
	// swagger:operation GET /teams/{id}/groups organization orgListTeamGroups
	// ---
	// summary: List the groups a team is scoped to
	// produces:
	// - application/json
	// parameters:
	// - name: id
	//   in: path
	//   description: id of the team
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/OrgGroupList"
	//   default:
	//     "$ref": "#/responses/error"
	org, team := ctx.Org.Organization, ctx.Org.Team
	tree, err := organization.LoadGroupTree(ctx, org.ID)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ids, err := organization.GetTeamGroupIDs(ctx, team.ID)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	result := make([]*api.OrgGroup, 0, len(ids))
	for _, id := range ids {
		if g := tree.Get(id); g != nil {
			result = append(result, convert.ToOrgGroup(ctx, org, tree, g))
		}
	}
	ctx.SetTotalCountHeader(int64(len(result)))
	ctx.JSON(http.StatusOK, result)
}

func changeTeamGroups(ctx *context.APIContext, change func(ids []int64, groupID int64) ([]int64, bool)) {
	org, team := ctx.Org.Organization, ctx.Org.Team
	group, err := organization.GetGroupByID(ctx, org.ID, ctx.PathParamInt64("groupid"))
	if organization.IsErrGroupNotExist(err) {
		ctx.APIErrorNotFound()
		return
	} else if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	if team.IsOwnerTeam() {
		ctx.APIError(http.StatusUnprocessableEntity, "the owners team includes all repositories")
		return
	}
	changed, err := org_service.ChangeTeamGroupScope(ctx, team, func(ids []int64) ([]int64, bool) { return change(ids, group.ID) })
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	} else if !changed {
		ctx.APIErrorNotFound()
		return
	}
	ctx.Status(http.StatusNoContent)
}

// AddTeamGroup scopes a team to a group, in addition to its other groups
func AddTeamGroup(ctx *context.APIContext) {
	// swagger:operation PUT /teams/{id}/groups/{groupid} organization orgAddTeamGroup
	// ---
	// summary: Add a group to a team's repository scope, turning a team with specific or all repositories into a group-scoped one
	// parameters:
	// - name: id
	//   in: path
	//   description: id of the team
	//   type: integer
	//   format: int64
	//   required: true
	// - name: groupid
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
	changeTeamGroups(ctx, func(ids []int64, groupID int64) ([]int64, bool) {
		if !slices.Contains(ids, groupID) {
			ids = append(ids, groupID)
		}
		return ids, true
	})
}

// RemoveTeamGroup removes a group from a team's repository scope
func RemoveTeamGroup(ctx *context.APIContext) {
	// swagger:operation DELETE /teams/{id}/groups/{groupid} organization orgRemoveTeamGroup
	// ---
	// summary: Remove a group from a team's repository scope, the team stays scoped to its other groups
	// parameters:
	// - name: id
	//   in: path
	//   description: id of the team
	//   type: integer
	//   format: int64
	//   required: true
	// - name: groupid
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
	changeTeamGroups(ctx, func(ids []int64, groupID int64) ([]int64, bool) {
		idx := slices.Index(ids, groupID)
		if idx < 0 {
			return nil, false
		}
		return slices.Delete(ids, idx, idx+1), true
	})
}
