// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"gitea.dev/routers/api/v1/shared"
	"gitea.dev/services/context"
)

// ListScopedWorkflowSources lists an organization's scoped workflow sources
func ListScopedWorkflowSources(ctx *context.APIContext) {
	// swagger:operation GET /orgs/{org}/actions/scoped-workflows/sources organization getOrgScopedWorkflowSources
	// ---
	// summary: List an organization's scoped workflow sources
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
	//     "$ref": "#/responses/ScopedWorkflowSourceList"
	//   default:
	//     "$ref": "#/responses/error"

	shared.ListScopedWorkflowSources(ctx, ctx.Org.Organization.ID)
}

// AddScopedWorkflowSource adds a repository of an organization as one of its scoped workflow sources
func AddScopedWorkflowSource(ctx *context.APIContext) {
	// swagger:operation PUT /orgs/{org}/actions/scoped-workflows/sources/{repo} organization addOrgScopedWorkflowSource
	// ---
	// summary: Add a repository of an organization as one of its scoped workflow sources
	// description: Succeeds without changes if the repository already is a source.
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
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

	shared.AddScopedWorkflowSource(ctx, ctx.Org.Organization.ID)
}

// RemoveScopedWorkflowSource removes a scoped workflow source of an organization
func RemoveScopedWorkflowSource(ctx *context.APIContext) {
	// swagger:operation DELETE /orgs/{org}/actions/scoped-workflows/sources/{repo} organization removeOrgScopedWorkflowSource
	// ---
	// summary: Remove a scoped workflow source of an organization
	// produces:
	// - application/json
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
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

	shared.RemoveScopedWorkflowSource(ctx, ctx.Org.Organization.ID)
}
