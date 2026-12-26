// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"gitea.dev/routers/api/v1/shared"
	"gitea.dev/services/context"
)

// ListMyPinnedRepos lists the repositories pinned to the profile of the authenticated user
func ListMyPinnedRepos(ctx *context.APIContext) {
	// swagger:operation GET /user/pinned user userCurrentListPinnedRepos
	// ---
	// summary: List the repos pinned to the authenticated user's profile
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
	//     "$ref": "#/responses/RepositoryList"
	//   default:
	//     "$ref": "#/responses/error"

	listPinnedRepos(ctx, ctx.Doer)
}

// PinRepo pins a repository to the profile of the authenticated user
func PinRepo(ctx *context.APIContext) {
	// swagger:operation PUT /user/pinned/{owner}/{repo} user userCurrentPinRepo
	// ---
	// summary: Pin a repo to the authenticated user's profile
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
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

	shared.PinRepo(ctx, ctx.Doer)
}

// UnpinRepo unpins a repository from the profile of the authenticated user
func UnpinRepo(ctx *context.APIContext) {
	// swagger:operation DELETE /user/pinned/{owner}/{repo} user userCurrentUnpinRepo
	// ---
	// summary: Unpin a repo from the authenticated user's profile
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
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

	shared.UnpinRepo(ctx, ctx.Doer)
}

// MovePinnedRepo moves a pinned repository on the profile of the authenticated user
func MovePinnedRepo(ctx *context.APIContext) {
	// swagger:operation PATCH /user/pinned/{owner}/{repo}/{position} user userCurrentMovePinnedRepo
	// ---
	// summary: Move a pinned repo to the given position on the authenticated user's profile
	// parameters:
	// - name: owner
	//   in: path
	//   description: owner of the repo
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

	shared.MovePinnedRepo(ctx, ctx.Doer)
}
