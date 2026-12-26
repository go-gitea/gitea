// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"gitea.dev/routers/api/v1/shared"
	"gitea.dev/services/context"
)

// PinRepo pins a repository of an organization to its profile
func PinRepo(ctx *context.APIContext) {
	// swagger:operation PUT /orgs/{org}/pinned/{repo} organization orgPinRepo
	// ---
	// summary: Pin a repo of an organization to its profile
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	shared.PinRepo(ctx, ctx.Org.Organization.AsUser())
}

// UnpinRepo unpins a repository from the profile of an organization
func UnpinRepo(ctx *context.APIContext) {
	// swagger:operation DELETE /orgs/{org}/pinned/{repo} organization orgUnpinRepo
	// ---
	// summary: Unpin a repo from an organization's profile
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	shared.UnpinRepo(ctx, ctx.Org.Organization.AsUser())
}

// MovePinnedRepo moves a pinned repository on the profile of an organization
func MovePinnedRepo(ctx *context.APIContext) {
	// swagger:operation PATCH /orgs/{org}/pinned/{repo}/{position} organization orgMovePinnedRepo
	// ---
	// summary: Move a pinned repo to the given position on an organization's profile
	// parameters:
	// - name: org
	//   in: path
	//   description: name of the organization
	//   type: string
	//   required: true
	// - name: repo
	//   in: path
	//   description: name of the repo
	//   type: string
	//   required: true
	// - name: position
	//   in: path
	//   description: the new position, starting at 1
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	shared.MovePinnedRepo(ctx, ctx.Org.Organization.AsUser())
}
