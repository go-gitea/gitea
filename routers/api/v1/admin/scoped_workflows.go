// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package admin

import (
	"gitea.dev/routers/api/v1/shared"
	"gitea.dev/services/context"
)

// ListScopedWorkflowSources lists the instance-level scoped workflow sources
func ListScopedWorkflowSources(ctx *context.APIContext) {
	// swagger:operation GET /admin/actions/scoped-workflows/sources admin getAdminScopedWorkflowSources
	// ---
	// summary: List the instance-level scoped workflow sources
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

	shared.ListScopedWorkflowSources(ctx, 0)
}

// AddScopedWorkflowSource adds a repository as an instance-level scoped workflow source
func AddScopedWorkflowSource(ctx *context.APIContext) {
	// swagger:operation PUT /admin/actions/scoped-workflows/sources/{owner}/{repo} admin addAdminScopedWorkflowSource
	// ---
	// summary: Add a repository as an instance-level scoped workflow source
	// description: Succeeds without changes if the repository already is a source.
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repository
	//   type: string
	//   required: true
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

	shared.AddScopedWorkflowSource(ctx, 0)
}

// RemoveScopedWorkflowSource removes an instance-level scoped workflow source
func RemoveScopedWorkflowSource(ctx *context.APIContext) {
	// swagger:operation DELETE /admin/actions/scoped-workflows/sources/{owner}/{repo} admin removeAdminScopedWorkflowSource
	// ---
	// summary: Remove an instance-level scoped workflow source
	// produces:
	// - application/json
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repository
	//   type: string
	//   required: true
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

	shared.RemoveScopedWorkflowSource(ctx, 0)
}
