// Copyright 2021 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"net/http"

	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/services/context"
	"gitea.dev/services/repository/files"
)

func toApplyDiffPatchOptions(opts *files.ChangeRepoFilesOptions, content string) *files.ApplyDiffPatchOptions {
	return &files.ApplyDiffPatchOptions{
		Content:   content,
		Message:   opts.Message,
		OldBranch: opts.OldBranch,
		NewBranch: opts.NewBranch,
		ForcePush: opts.ForcePush,
		Committer: opts.Committer,
		Author:    opts.Author,
		Dates:     opts.Dates,
		Signoff:   opts.Signoff,
	}
}

// ApplyDiffPatch handles API call for applying a patch
func ApplyDiffPatch(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/diffpatch repository repoApplyDiffPatch
	// ---
	// summary: Apply diff patch to repository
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
	// - name: body
	//   in: body
	//   required: true
	//   schema:
	//     "$ref": "#/definitions/ApplyDiffPatchFileOptions"
	// responses:
	//   "200":
	//     "$ref": "#/responses/FileResponse"
	//   default:
	//     "$ref": "#/responses/error"
	apiOpts, changeRepoFileOpts := getAPIChangeRepoFileOptions[*api.ApplyDiffPatchFileOptions](ctx)
	opts := toApplyDiffPatchOptions(changeRepoFileOpts, apiOpts.Content)
	opts.Message = util.IfZero(opts.Message, "apply-patch")

	fileResponse, err := files.ApplyDiffPatch(ctx, ctx.Repo.Repository, ctx.Doer, opts)
	if err != nil {
		handleChangeRepoFilesError(ctx, err)
	} else {
		ctx.JSON(http.StatusCreated, fileResponse)
	}
}
