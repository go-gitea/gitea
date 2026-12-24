// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"net/http"

	api "gitea.dev/modules/structs"
	"gitea.dev/services/context"
	"gitea.dev/services/repository/files"
)

// CherryPick handles API call for cherry-picking a commit
func CherryPick(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/commits/{sha}/cherry-pick repository repoCherryPick
	// ---
	// summary: Cherry-pick a commit onto a branch
	// description: Merge commits are applied relative to their first parent. Returns 409 on conflicts and 422 if the branch would not change.
	// consumes:
	// - application/json
	// produces:
	// - application/json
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
	// - name: sha
	//   in: path
	//   description: SHA of the commit to cherry-pick
	//   type: string
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/CherryPickOptions"
	// responses:
	//   "201":
	//     "$ref": "#/responses/FileResponse"
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"
	cherryPickOrRevert(ctx, false)
}

// RevertCommit handles API call for reverting a commit
func RevertCommit(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/commits/{sha}/revert repository repoRevertCommit
	// ---
	// summary: Revert a commit on a branch
	// description: Merge commits are reverted relative to their first parent. Returns 409 on conflicts and 422 if the branch would not change.
	// consumes:
	// - application/json
	// produces:
	// - application/json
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
	// - name: sha
	//   in: path
	//   description: SHA of the commit to revert
	//   type: string
	//   required: true
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/CherryPickOptions"
	// responses:
	//   "201":
	//     "$ref": "#/responses/FileResponse"
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"
	cherryPickOrRevert(ctx, true)
}

func cherryPickOrRevert(ctx *context.APIContext, revert bool) {
	apiOpts, changeRepoFileOpts := getAPIChangeRepoFileOptions[*api.CherryPickOptions](ctx)
	opts := toApplyDiffPatchOptions(changeRepoFileOpts, ctx.PathParam("sha"))
	opts.DryRun = apiOpts.DryRun
	fileResponse, err := files.CherryPick(ctx, ctx.Repo.Repository, ctx.Doer, revert, opts)
	if err != nil {
		handleChangeRepoFilesError(ctx, err)
	} else if apiOpts.DryRun {
		ctx.Status(http.StatusNoContent)
	} else {
		ctx.JSON(http.StatusCreated, fileResponse)
	}
}
