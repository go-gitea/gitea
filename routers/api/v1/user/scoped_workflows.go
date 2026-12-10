// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"gitea.dev/routers/api/v1/shared"
	"gitea.dev/services/context"
)

// ListScopedWorkflowSources lists the authenticated user's scoped workflow sources
func ListScopedWorkflowSources(ctx *context.APIContext) {
	// swagger:operation GET /user/actions/scoped-workflows/sources user getUserScopedWorkflowSources
	// ---
	// summary: List the authenticated user's scoped workflow sources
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
	//     "$ref": "#/responses/ScopedWorkflowSourceList"
	//   default:
	//     "$ref": "#/responses/error"

	shared.ListScopedWorkflowSources(ctx, ctx.Doer.ID)
}

// AddScopedWorkflowSource adds a repository of the authenticated user as one of their scoped workflow sources
func AddScopedWorkflowSource(ctx *context.APIContext) {
	// swagger:operation PUT /user/actions/scoped-workflows/sources/{repo} user addUserScopedWorkflowSource
	// ---
	// summary: Add a repository of the authenticated user as one of their scoped workflow sources
	// description: Succeeds without changes if the repository already is a source.
	// produces:
	// - application/json
	// parameters:
	// - name: repo
	//   in: path
	//   description: name of the repository
	//   type: string
	//   required: true
	// responses:
	//   "204":
	//     description: No Content
	//   default:
	//     "$ref": "#/responses/error"

	shared.AddScopedWorkflowSource(ctx, ctx.Doer.ID)
}

// RemoveScopedWorkflowSource removes a scoped workflow source of the authenticated user
func RemoveScopedWorkflowSource(ctx *context.APIContext) {
	// swagger:operation DELETE /user/actions/scoped-workflows/sources/{repo} user removeUserScopedWorkflowSource
	// ---
	// summary: Remove a scoped workflow source of the authenticated user
	// produces:
	// - application/json
	// parameters:
	// - name: repo
	//   in: path
	//   description: name of the repository
	//   type: string
	//   required: true
	// responses:
	//   "204":
	//     description: No Content
	//   default:
	//     "$ref": "#/responses/error"

	shared.RemoveScopedWorkflowSource(ctx, ctx.Doer.ID)
}
