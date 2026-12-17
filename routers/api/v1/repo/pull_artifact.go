// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"net/http"
	"slices"
	"strings"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	attachment_service "gitea.dev/services/attachment"
	"gitea.dev/services/context"
	"gitea.dev/services/context/upload"
	"gitea.dev/services/convert"
	pull_service "gitea.dev/services/pull"
)

func getPullForArtifacts(ctx *context.APIContext) *issues_model.Issue {
	if !setting.Repository.PullRequest.EnableArtifacts {
		ctx.APIErrorNotFound()
		return nil
	}
	issue := getRepoIssueByIndexForDoer(ctx, ctx.PathParamInt64("index"))
	if issue == nil {
		return nil
	}
	if !issue.IsPull {
		ctx.APIErrorNotFound()
		return nil
	}
	return issue
}

// getPullArtifactForWrite finds the artifact by number, or by name among the doer's own artifacts
func getPullArtifactForWrite(ctx *context.APIContext) *pull_model.Artifact {
	issue := getPullForArtifacts(ctx)
	if issue == nil {
		return nil
	}
	art, err := pull_service.GetArtifactByIdentifier(ctx, issue.ID, ctx.Doer, ctx.PathParam("identifier"))
	if err != nil {
		ctx.APIErrorAuto(err)
		return nil
	}
	return art
}

func artifactListOptions(ctx *context.APIContext) (page, pageSize int) {
	// GitHub clients send per_page
	return max(ctx.FormInt("page"), 1), convert.ToCorrectPageSize(util.IfZero(ctx.FormInt("limit"), ctx.FormInt("per_page")))
}

func writePullArtifact(ctx *context.APIContext, status int, art *pull_model.Artifact) {
	ver, err := pull_model.GetArtifactVersion(ctx, art.ID, art.LatestVersion)
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	apiArt, err := convert.NewPullArtifactConverter(ctx.Doer).Artifact(ctx, art, ver)
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	ctx.JSON(status, apiArt)
}

// ListPullArtifacts lists the artifacts of a pull request
func ListPullArtifacts(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/pulls/{index}/artifacts repository repoListPullArtifacts
	// ---
	// summary: List the artifacts of a pull request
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
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: commit_oid
	//   in: query
	//   description: "`current` (default) for the versions made for the head commit or without a commit, a full commit ID, or `all` for the newest version of every artifact"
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
	//     "$ref": "#/responses/PullArtifactList"
	//   default:
	//     "$ref": "#/responses/error"

	issue := getPullForArtifacts(ctx)
	if issue == nil {
		return
	}

	var sel pull_model.ArtifactVersionSelector
	switch commitOID := ctx.FormString("commit_oid"); commitOID {
	case "all":
		sel.All = true
	case "", "current":
		headCommitID, err := pull_service.GetPullHeadCommitID(ctx, ctx.Repo.GitRepo, issue)
		if err != nil {
			ctx.APIErrorAuto(err)
			return
		}
		sel.CommitOID = headCommitID
	default:
		sel.CommitOID = strings.ToLower(commitOID)
	}

	arts, err := pull_model.FindArtifactsByIssueID(ctx, issue.ID)
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	picked, err := pull_model.PickArtifactVersions(ctx, arts, sel)
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	arts = slices.DeleteFunc(arts, func(art *pull_model.Artifact) bool { return picked[art.ID] == nil })

	page, pageSize := artifactListOptions(ctx)
	total := len(arts)
	start := min((page-1)*pageSize, total)
	arts = arts[start:min(start+pageSize, total)]
	vers, err := pull_model.FindSelectedArtifactVersions(ctx, arts, sel) // bodies are only loaded for the requested page
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}

	converter := convert.NewPullArtifactConverter(ctx.Doer)
	apiArts := make([]*api.PullArtifact, 0, len(arts))
	for _, art := range arts {
		if ver, ok := vers[art.ID]; ok {
			apiArt, err := converter.Artifact(ctx, art, ver)
			if err != nil {
				ctx.APIErrorAuto(err)
				return
			}
			apiArts = append(apiArts, apiArt)
		}
	}
	ctx.SetLinkHeader(int64(total), pageSize)
	ctx.SetTotalCountHeader(int64(total))
	ctx.JSON(http.StatusOK, apiArts)
}

// GetPullArtifact gets an artifact of a pull request with its versions
func GetPullArtifact(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/pulls/{index}/artifacts/{identifier} repository repoGetPullArtifact
	// ---
	// summary: Get an artifact of a pull request with its versions, newest first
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
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: identifier
	//   in: path
	//   description: number of the artifact
	//   type: string
	//   required: true
	// - name: page
	//   in: query
	//   description: page number of versions to return (1-based)
	//   type: integer
	// - name: limit
	//   in: query
	//   description: page size of versions
	//   type: integer
	// responses:
	//   "200":
	//     "$ref": "#/responses/PullArtifactWithVersions"
	//   default:
	//     "$ref": "#/responses/error"

	issue := getPullForArtifacts(ctx)
	if issue == nil {
		return
	}
	number, ok := pull_service.ParseArtifactNumber(ctx.PathParam("identifier"))
	if !ok { // like GitHub, names are only accepted by the write endpoints
		ctx.APIErrorNotFound()
		return
	}
	art, err := pull_model.GetArtifactByNumber(ctx, issue.ID, number)
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	latest, err := pull_model.GetArtifactVersion(ctx, art.ID, art.LatestVersion)
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	page, pageSize := artifactListOptions(ctx)
	vers, hasNext, err := pull_model.FindArtifactVersions(ctx, art.ID, db.ListOptions{Page: page, PageSize: pageSize})
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}

	converter := convert.NewPullArtifactConverter(ctx.Doer)
	res := &api.PullArtifactWithVersions{Versions: make([]*api.PullArtifactVersion, 0, len(vers)), HasNextPage: hasNext}
	if res.Artifact, err = converter.Artifact(ctx, art, latest); err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	for _, ver := range vers {
		apiVer, err := converter.Version(ctx, art, ver)
		if err != nil {
			ctx.APIErrorAuto(err)
			return
		}
		res.Versions = append(res.Versions, apiVer)
	}
	ctx.JSON(http.StatusOK, res)
}

// PutPullArtifact creates or replaces the doer's artifact with the given name
func PutPullArtifact(ctx *context.APIContext) {
	// swagger:operation PUT /repos/{owner}/{repo}/pulls/{index}/artifacts/{identifier} repository repoPutPullArtifact
	// ---
	// summary: Create or replace your artifact with the given name on a pull request, replacing adds a version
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
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: identifier
	//   in: path
	//   description: name of the artifact, not only digits
	//   type: string
	//   required: true
	// - name: body
	//   in: body
	//   schema:
	//     "$ref": "#/definitions/PutPullArtifactOption"
	// responses:
	//   "200":
	//     "$ref": "#/responses/PullArtifact"
	//   "201":
	//     "$ref": "#/responses/PullArtifact"
	//   default:
	//     "$ref": "#/responses/error"

	issue := getPullForArtifacts(ctx)
	if issue == nil {
		return
	}
	form := web.GetForm[*api.PutPullArtifactOption](ctx)
	if form.Body == nil {
		ctx.APIError(http.StatusUnprocessableEntity, "body is required")
		return
	}
	art, created, err := pull_service.PublishArtifact(ctx, ctx.Repo.GitRepo, issue, ctx.Doer, ctx.PathParam("identifier"), pull_service.PublishArtifactOptions{
		Type:      pull_model.ArtifactType(form.Type),
		Body:      *form.Body,
		CommitOID: form.CommitOID,
	})
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	writePullArtifact(ctx, util.Iif(created, http.StatusCreated, http.StatusOK), art)
}

// EditPullArtifact publishes a new version of an artifact
func EditPullArtifact(ctx *context.APIContext) {
	// swagger:operation PATCH /repos/{owner}/{repo}/pulls/{index}/artifacts/{identifier} repository repoEditPullArtifact
	// ---
	// summary: Publish a new version of a pull request artifact, by number or by the name of your own artifact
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
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: identifier
	//   in: path
	//   description: number of the artifact, or the name of your own artifact
	//   type: string
	//   required: true
	// - name: body
	//   in: body
	//   schema:
	//     "$ref": "#/definitions/EditPullArtifactOption"
	// responses:
	//   "200":
	//     "$ref": "#/responses/PullArtifact"
	//   default:
	//     "$ref": "#/responses/error"

	art := getPullArtifactForWrite(ctx)
	if art == nil {
		return
	}
	form := web.GetForm[*api.EditPullArtifactOption](ctx)
	if err := pull_service.UpdateArtifact(ctx, ctx.Repo.GitRepo, art, ctx.Doer, pull_service.UpdateArtifactOptions{Body: form.Body, CommitOID: form.CommitOID}); err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	writePullArtifact(ctx, http.StatusOK, art)
}

// DeletePullArtifact deletes an artifact with all its versions and files
func DeletePullArtifact(ctx *context.APIContext) {
	// swagger:operation DELETE /repos/{owner}/{repo}/pulls/{index}/artifacts/{identifier} repository repoDeletePullArtifact
	// ---
	// summary: Delete a pull request artifact, by number or by the name of your own artifact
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
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: identifier
	//   in: path
	//   description: number of the artifact, or the name of your own artifact
	//   type: string
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	art := getPullArtifactForWrite(ctx)
	if art == nil {
		return
	}
	if err := pull_service.DeleteArtifact(ctx, art); err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	ctx.Status(http.StatusNoContent)
}

// ListPullArtifactFiles lists the files of an artifact
func ListPullArtifactFiles(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/pulls/{index}/artifacts/{identifier}/assets repository repoListPullArtifactFiles
	// ---
	// summary: List the files of a pull request artifact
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
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: identifier
	//   in: path
	//   description: number of the artifact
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
	//     "$ref": "#/responses/AttachmentList"
	//   default:
	//     "$ref": "#/responses/error"

	issue := getPullForArtifacts(ctx)
	if issue == nil {
		return
	}
	number, ok := pull_service.ParseArtifactNumber(ctx.PathParam("identifier"))
	if !ok {
		ctx.APIErrorNotFound()
		return
	}
	art, err := pull_model.GetArtifactByNumber(ctx, issue.ID, number)
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	attachments, err := repo_model.GetAttachmentsByPullArtifactID(ctx, art.ID)
	if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	page, pageSize := artifactListOptions(ctx)
	total := len(attachments)
	start := min((page-1)*pageSize, total)
	ctx.SetLinkHeader(int64(total), pageSize)
	ctx.SetTotalCountHeader(int64(total))
	ctx.JSON(http.StatusOK, convert.ToAPIAttachments(ctx, ctx.Repo.Repository, attachments[start:min(start+pageSize, total)]))
}

// CreatePullArtifactFile uploads a file that an artifact's body references by name
func CreatePullArtifactFile(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/pulls/{index}/artifacts/{identifier}/assets repository repoCreatePullArtifactFile
	// ---
	// summary: Upload a file, such as a screenshot, that the artifact's body references by its name. A file with the same name is replaced.
	// produces:
	// - application/json
	// consumes:
	// - multipart/form-data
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
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: identifier
	//   in: path
	//   description: number of the artifact, or the name of your own artifact
	//   type: string
	//   required: true
	// - name: name
	//   in: query
	//   description: name of the file, defaults to the uploaded file's name
	//   type: string
	// - name: attachment
	//   in: formData
	//   description: file to upload
	//   type: file
	//   required: true
	// responses:
	//   "201":
	//     "$ref": "#/responses/Attachment"
	//   default:
	//     "$ref": "#/responses/error"

	art := getPullArtifactForWrite(ctx)
	if art == nil {
		return
	}
	file, header, err := ctx.Req.FormFile("attachment")
	if err != nil {
		ctx.APIError(http.StatusBadRequest, err.Error())
		return
	}
	defer file.Close()

	attach, err := pull_service.UploadArtifactFile(ctx, art, ctx.Doer, util.IfZero(ctx.FormString("name"), header.Filename),
		attachment_service.NewLimitedUploaderKnownSize(file, header.Size))
	if upload.IsErrFileTypeForbidden(err) {
		ctx.APIError(http.StatusUnprocessableEntity, err.Error())
		return
	} else if err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	ctx.JSON(http.StatusCreated, convert.ToAPIAttachment(ctx, ctx.Repo.Repository, attach))
}

// DeletePullArtifactFile deletes a file of an artifact
func DeletePullArtifactFile(ctx *context.APIContext) {
	// swagger:operation DELETE /repos/{owner}/{repo}/pulls/{index}/artifacts/{identifier}/assets/{file_name} repository repoDeletePullArtifactFile
	// ---
	// summary: Delete a file of a pull request artifact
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
	// - name: index
	//   in: path
	//   description: index of the pull request
	//   type: integer
	//   format: int64
	//   required: true
	// - name: identifier
	//   in: path
	//   description: number of the artifact, or the name of your own artifact
	//   type: string
	//   required: true
	// - name: file_name
	//   in: path
	//   description: name of the file
	//   type: string
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	art := getPullArtifactForWrite(ctx)
	if art == nil {
		return
	}
	if err := pull_service.DeleteArtifactFile(ctx, art, ctx.PathParam("file_name")); err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	ctx.Status(http.StatusNoContent)
}
