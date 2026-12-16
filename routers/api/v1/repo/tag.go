// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	audit_model "gitea.dev/models/audit"
	git_model "gitea.dev/models/git"
	"gitea.dev/models/organization"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/routers/api/v1/utils"
	"gitea.dev/services/audit"
	"gitea.dev/services/context"
	"gitea.dev/services/convert"
	release_service "gitea.dev/services/release"
)

// ListTags list all the tags of a repository
func ListTags(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/tags repository repoListTags
	// ---
	// summary: List a repository's tags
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
	// - name: page
	//   in: query
	//   description: page number of results to return (1-based)
	//   type: integer
	// - name: limit
	//   in: query
	//   description: page size of results, default maximum page size is 50
	//   type: integer
	// responses:
	//   "200":
	//     "$ref": "#/responses/TagList"
	//   default:
	//     "$ref": "#/responses/error"

	listOpts := utils.GetListOptions(ctx)

	tags, total, err := ctx.Repo.GitRepo.GetTagInfos(ctx, listOpts.Page, listOpts.PageSize)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	apiTags := make([]*api.Tag, len(tags))
	for i := range tags {
		apiTags[i] = convert.ToTag(ctx.Repo.Repository, tags[i])
	}

	ctx.SetTotalCountHeader(int64(total))
	ctx.JSON(http.StatusOK, &apiTags)
}

// GetAnnotatedTag get the tag of a repository.
func GetAnnotatedTag(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/git/tags/{sha} repository GetAnnotatedTag
	// ---
	// summary: Gets the tag object of an annotated tag (not lightweight tags)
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
	//   description: sha of the tag. The Git tags API only supports annotated tag objects, not lightweight tags.
	//   type: string
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/AnnotatedTag"
	//   default:
	//     "$ref": "#/responses/error"

	sha := ctx.PathParam("sha")
	if len(sha) == 0 {
		ctx.APIError(http.StatusBadRequest, "SHA not provided")
		return
	}

	tag, err := ctx.Repo.GitRepo.GetAnnotatedTag(ctx, sha)
	if err != nil {
		ctx.APIError(http.StatusBadRequest, err.Error())
		return
	}

	commit, err := ctx.Repo.GitRepo.GetTagCommit(ctx, tag.Name)
	if err != nil {
		ctx.APIError(http.StatusBadRequest, err.Error())
		return
	}
	ctx.JSON(http.StatusOK, convert.ToAnnotatedTag(ctx, ctx.Repo.Repository, tag, commit))
}

// GetTag get the tag of a repository
func GetTag(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/tags/{tag} repository repoGetTag
	// ---
	// summary: Get the tag of a repository by tag name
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
	// - name: tag
	//   in: path
	//   description: name of tag
	//   type: string
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/Tag"
	//   default:
	//     "$ref": "#/responses/error"
	tagName := ctx.PathParam("*")

	tag, err := ctx.Repo.GitRepo.GetTag(ctx, tagName)
	if err != nil {
		ctx.APIErrorNotFound("tag doesn't exist: " + tagName)
		return
	}
	ctx.JSON(http.StatusOK, convert.ToTag(ctx.Repo.Repository, tag))
}

// CreateTag create a new git tag in a repository
func CreateTag(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/tags repository repoCreateTag
	// ---
	// summary: Create a new git tag in a repository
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
	//   schema:
	//     "$ref": "#/definitions/CreateTagOption"
	// responses:
	//   "200":
	//     "$ref": "#/responses/Tag"
	//   default:
	//     "$ref": "#/responses/error"
	form := web.GetForm[*api.CreateTagOption](ctx)

	// If target is not provided use default branch
	if len(form.Target) == 0 {
		form.Target = ctx.Repo.Repository.DefaultBranch
	}

	commit, err := ctx.Repo.GitRepo.GetCommit(ctx, form.Target)
	if err != nil {
		ctx.APIError(http.StatusNotFound, fmt.Sprintf("target not found: %v", err))
		return
	}

	if err := release_service.CreateNewTag(ctx, ctx.Doer, ctx.Repo.Repository, commit.ID.String(), form.TagName, form.Message); err != nil {
		if release_service.IsErrTagAlreadyExists(err) {
			ctx.APIError(http.StatusConflict, err.Error())
			return
		}
		if release_service.IsErrProtectedTagName(err) {
			ctx.APIError(http.StatusUnprocessableEntity, "user not allowed to create protected tag")
			return
		}

		ctx.APIErrorInternal(err)
		return
	}

	tag, err := ctx.Repo.GitRepo.GetTag(ctx, form.TagName)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.JSON(http.StatusCreated, convert.ToTag(ctx.Repo.Repository, tag))
}

// DeleteTag delete a specific tag of in a repository by name
func DeleteTag(ctx *context.APIContext) {
	// swagger:operation DELETE /repos/{owner}/{repo}/tags/{tag} repository repoDeleteTag
	// ---
	// summary: Delete a repository's tag by name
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
	// - name: tag
	//   in: path
	//   description: name of tag to delete
	//   type: string
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"
	tagName := ctx.PathParam("*")

	tag, err := repo_model.GetRelease(ctx, ctx.Repo.Repository.ID, tagName)
	if err != nil {
		if repo_model.IsErrReleaseNotExist(err) {
			ctx.APIErrorNotFound()
			return
		}
		ctx.APIErrorInternal(err)
		return
	}

	if !tag.IsTag {
		ctx.APIError(http.StatusConflict, "a tag attached to a release cannot be deleted directly")
		return
	}

	if err = release_service.DeleteReleaseByID(ctx, ctx.Repo.Repository, tag, ctx.Doer, true); err != nil {
		if release_service.IsErrProtectedTagName(err) {
			ctx.APIError(http.StatusUnprocessableEntity, "user not allowed to delete protected tag")
			return
		}
		ctx.APIErrorInternal(err)
		return
	}

	ctx.Status(http.StatusNoContent)
}

// ListTagProtection lists tag protections for a repo
func ListTagProtection(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/tag_protections repository repoListTagProtection
	// ---
	// summary: List tag protections for a repository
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
	// responses:
	//   "200":
	//     "$ref": "#/responses/TagProtectionList"

	repo := ctx.Repo.Repository
	pts, err := git_model.GetProtectedTags(ctx, repo.ID)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	apiPts := make([]*api.TagProtection, len(pts))
	for i := range pts {
		apiPts[i] = convert.ToTagProtection(ctx, pts[i], repo)
	}

	ctx.JSON(http.StatusOK, apiPts)
}

// GetTagProtection gets a tag protection
func GetTagProtection(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/tag_protections/{id} repository repoGetTagProtection
	// ---
	// summary: Get a specific tag protection for the repository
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
	// - name: id
	//   in: path
	//   description: id of the tag protect to get
	//   type: integer
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/TagProtection"
	//   default:
	//     "$ref": "#/responses/error"

	repo := ctx.Repo.Repository
	id := ctx.PathParamInt64("id")
	pt, err := git_model.GetProtectedTagByID(ctx, id)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	if pt == nil || repo.ID != pt.RepoID {
		ctx.APIErrorNotFound()
		return
	}

	ctx.JSON(http.StatusOK, convert.ToTagProtection(ctx, pt, repo))
}

// CreateTagProtection creates a tag protection for a repo
func CreateTagProtection(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/tag_protections repository repoCreateTagProtection
	// ---
	// summary: Create a tag protections for a repository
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
	//   schema:
	//     "$ref": "#/definitions/CreateTagProtectionOption"
	// responses:
	//   "201":
	//     "$ref": "#/responses/TagProtection"
	//   default:
	//     "$ref": "#/responses/error"

	form := web.GetForm[*api.CreateTagProtectionOption](ctx)
	repo := ctx.Repo.Repository

	namePattern := strings.TrimSpace(form.NamePattern)
	if namePattern == "" {
		ctx.APIError(http.StatusBadRequest, "name_pattern are empty")
		return
	}

	if len(form.WhitelistUsernames) == 0 && len(form.WhitelistTeams) == 0 &&
		len(form.DeleteWhitelistUsernames) == 0 && len(form.DeleteWhitelistTeams) == 0 &&
		!optional.FromPtr(form.AllowCreateWriteAccess).Value() && !optional.FromPtr(form.AllowDeleteWriteAccess).Value() {
		ctx.APIError(http.StatusBadRequest, "no whitelist_usernames, whitelist_teams or write access option is set")
		return
	}

	pt, err := git_model.GetProtectedTagByNamePattern(ctx, repo.ID, namePattern)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	} else if pt != nil {
		ctx.APIError(http.StatusForbidden, "Tag protection already exist")
		return
	}

	protectTag := &git_model.ProtectedTag{
		RepoID:      repo.ID,
		NamePattern: namePattern,
	}
	if !resolveTagProtectionAllowlist(ctx, repo, form.WhitelistUsernames, form.WhitelistTeams, &protectTag.AllowlistUserIDs, &protectTag.AllowlistTeamIDs) ||
		!resolveTagProtectionAllowlist(ctx, repo, form.DeleteWhitelistUsernames, form.DeleteWhitelistTeams, &protectTag.DeleteAllowlistUserIDs, &protectTag.DeleteAllowlistTeamIDs) {
		return
	}
	protectTag.AllowCreateWriters = optional.FromPtr(form.AllowCreateWriteAccess).Value()
	protectTag.AllowDeleteWriters = optional.FromPtr(form.AllowDeleteWriteAccess).Value()
	if form.DeleteWhitelistUsernames == nil && form.DeleteWhitelistTeams == nil && form.AllowDeleteWriteAccess == nil {
		// keep the behavior of clients that only know the combined allowlist
		protectTag.DeleteAllowlistUserIDs = protectTag.AllowlistUserIDs
		protectTag.DeleteAllowlistTeamIDs = protectTag.AllowlistTeamIDs
		protectTag.AllowDeleteWriters = protectTag.AllowCreateWriters
	}
	if err := git_model.InsertProtectedTag(ctx, protectTag); err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	audit.Record(ctx, audit_model.RepositoryTagProtectionAdd, repo, "pattern", protectTag.NamePattern)

	pt, err = git_model.GetProtectedTagByID(ctx, protectTag.ID)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	if pt == nil || pt.RepoID != repo.ID {
		ctx.APIErrorInternal(err)
		return
	}

	ctx.JSON(http.StatusCreated, convert.ToTagProtection(ctx, pt, repo))
}

// EditTagProtection edits a tag protection for a repo
func EditTagProtection(ctx *context.APIContext) {
	// swagger:operation PATCH /repos/{owner}/{repo}/tag_protections/{id} repository repoEditTagProtection
	// ---
	// summary: Edit a tag protections for a repository. Only fields that are set will be changed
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
	// - name: id
	//   in: path
	//   description: id of protected tag
	//   type: integer
	//   required: true
	// - name: body
	//   in: body
	//   schema:
	//     "$ref": "#/definitions/EditTagProtectionOption"
	// responses:
	//   "200":
	//     "$ref": "#/responses/TagProtection"
	//   default:
	//     "$ref": "#/responses/error"

	repo := ctx.Repo.Repository
	form := web.GetForm[*api.EditTagProtectionOption](ctx)

	id := ctx.PathParamInt64("id")
	pt, err := git_model.GetProtectedTagByID(ctx, id)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	if pt == nil || pt.RepoID != repo.ID {
		ctx.APIErrorNotFound()
		return
	}

	if form.NamePattern != nil {
		pt.NamePattern = *form.NamePattern
	}

	if form.WhitelistUsernames != nil || form.WhitelistTeams != nil {
		users, teams := pt.AllowlistUserIDs, pt.AllowlistTeamIDs
		if form.WhitelistUsernames != nil {
			users = nil
		}
		if form.WhitelistTeams != nil {
			teams = nil
		}
		if !resolveTagProtectionAllowlist(ctx, repo, form.WhitelistUsernames, form.WhitelistTeams, &users, &teams) {
			return
		}
		pt.AllowlistUserIDs, pt.AllowlistTeamIDs = users, teams
	}
	if form.DeleteWhitelistUsernames != nil || form.DeleteWhitelistTeams != nil {
		users, teams := pt.DeleteAllowlistUserIDs, pt.DeleteAllowlistTeamIDs
		if form.DeleteWhitelistUsernames != nil {
			users = nil
		}
		if form.DeleteWhitelistTeams != nil {
			teams = nil
		}
		if !resolveTagProtectionAllowlist(ctx, repo, form.DeleteWhitelistUsernames, form.DeleteWhitelistTeams, &users, &teams) {
			return
		}
		pt.DeleteAllowlistUserIDs, pt.DeleteAllowlistTeamIDs = users, teams
	}
	if form.AllowCreateWriteAccess != nil {
		pt.AllowCreateWriters = *form.AllowCreateWriteAccess
	}
	if form.AllowDeleteWriteAccess != nil {
		pt.AllowDeleteWriters = *form.AllowDeleteWriteAccess
	}

	err = git_model.UpdateProtectedTag(ctx, pt)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	audit.Record(ctx, audit_model.RepositoryTagProtectionUpdate, repo, "pattern", pt.NamePattern)

	pt, err = git_model.GetProtectedTagByID(ctx, id)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	if pt == nil || pt.RepoID != repo.ID {
		ctx.APIErrorInternal(errors.New("new tag protection not found"))
		return
	}

	ctx.JSON(http.StatusOK, convert.ToTagProtection(ctx, pt, repo))
}

// resolveTagProtectionAllowlist converts names to IDs into userIDs/teamIDs (a nil name list leaves the target untouched).
// It writes the API error and returns false on failure.
func resolveTagProtectionAllowlist(ctx *context.APIContext, repo *repo_model.Repository, usernames, teamNames []string, userIDs, teamIDs *[]int64) bool {
	if usernames != nil {
		ids, err := user_model.GetDoerUserIDsByNamesWithSystem(ctx, usernames)
		if err != nil {
			if errors.Is(err, util.ErrNotExist) {
				ctx.APIError(http.StatusUnprocessableEntity, err.Error())
			} else {
				ctx.APIErrorInternal(err)
			}
			return false
		}
		*userIDs = ids
	}
	if teamNames != nil && repo.Owner.IsOrganization() {
		ids, err := organization.GetTeamIDsByNames(ctx, repo.OwnerID, teamNames, false)
		if err != nil {
			if organization.IsErrTeamNotExist(err) {
				ctx.APIError(http.StatusUnprocessableEntity, err.Error())
			} else {
				ctx.APIErrorInternal(err)
			}
			return false
		}
		*teamIDs = ids
	}
	return true
}

// DeleteTagProtection
func DeleteTagProtection(ctx *context.APIContext) {
	// swagger:operation DELETE /repos/{owner}/{repo}/tag_protections/{id} repository repoDeleteTagProtection
	// ---
	// summary: Delete a specific tag protection for the repository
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
	// - name: id
	//   in: path
	//   description: id of protected tag
	//   type: integer
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	repo := ctx.Repo.Repository
	id := ctx.PathParamInt64("id")
	pt, err := git_model.GetProtectedTagByID(ctx, id)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	if pt == nil || pt.RepoID != repo.ID {
		ctx.APIErrorNotFound()
		return
	}

	err = git_model.DeleteProtectedTag(ctx, pt)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	audit.Record(ctx, audit_model.RepositoryTagProtectionRemove, repo, "pattern", pt.NamePattern)

	ctx.Status(http.StatusNoContent)
}
