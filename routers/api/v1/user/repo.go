// Copyright 2017 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package user

import (
	"net/http"

	"gitea.dev/models/db"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/util"
	"gitea.dev/routers/api/v1/utils"
	"gitea.dev/services/context"
	"gitea.dev/services/convert"

	"xorm.io/builder"
)

// listUserRepos lists the repositories of the owner, a hidden owner without accessible repositories gets the response of a missing one
func listUserRepos(ctx *context.APIContext, owner *user_model.User, missingOwnerMsg string) {
	opts := repo_model.SearchRepoOptions{
		OwnerID:     owner.ID,
		Collaborate: optional.Some(false),
		Actor:       ctx.Doer,
		Private:     ctx.IsSigned,
		ListOptions: utils.GetListOptions(ctx),
		OrderBy:     "id ASC",
	}
	ownerCond := builder.Eq{"owner_id": owner.ID}
	var repos repo_model.RepositoryList
	var count int64
	var err error
	if _, isJob := user_model.GetActionsUserTaskID(ctx.Doer); isJob {
		repos, err = listJobTokenRepos(ctx, ownerCond)
		count = int64(len(repos))
		repos = util.PaginateSlice(repos, opts.Page, opts.PageSize)
	} else {
		cond := repo_model.SearchRepositoryCondition(opts)
		if ctx.IsSigned {
			// read collaborators of a public repository have no access record, which matters if its owner is private
			cond = cond.Or(ownerCond.And(repo_model.UserCollaborationRepoCond("id", ctx.Doer.ID), repo_model.DoerTokenRepoCond(ctx.Doer)))
		}
		repos, count, err = repo_model.SearchRepositoryByCondition(ctx, opts, cond, false)
	}
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	if count == 0 && !context.IsProfileVisibleToDoer(ctx, owner, ctx.Doer) {
		ctx.APIErrorNotFound(missingOwnerMsg)
		return
	}

	if err := repos.LoadAttributes(ctx); err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	apiRepos := make([]*api.Repository, 0, len(repos))
	for i := range repos {
		permission, err := access_model.GetDoerRepoPermission(ctx, repos[i], ctx.Doer)
		if err != nil {
			ctx.APIErrorInternal(err)
			return
		}
		if ctx.IsSigned && ctx.Doer.IsAdmin || permission.HasAnyUnitAccess() {
			apiRepos = append(apiRepos, convert.ToRepo(ctx, repos[i], permission))
		}
	}

	ctx.SetLinkHeader(count, opts.PageSize)
	ctx.SetTotalCountHeader(count)
	ctx.JSON(http.StatusOK, &apiRepos)
}

// listJobTokenRepos checks each repository, because SQL can't tell which private ones a job token can read
func listJobTokenRepos(ctx *context.APIContext, cond builder.Cond) (repos repo_model.RepositoryList, _ error) {
	all, _, err := repo_model.SearchRepositoryByCondition(ctx, repo_model.SearchRepoOptions{ListOptions: db.ListOptionsAll, OrderBy: "id ASC"}, cond, false)
	if err != nil {
		return nil, err
	}
	for _, repo := range all {
		permission, err := access_model.GetDoerRepoPermission(ctx, repo, ctx.Doer)
		if err != nil {
			return nil, err
		}
		if permission.HasAnyUnitAccess() {
			repos = append(repos, repo)
		}
	}
	return repos, nil
}

// ListUserRepos - list the repos owned by the given user.
func ListUserRepos(ctx *context.APIContext) {
	// swagger:operation GET /users/{username}/repos user userListRepos
	// ---
	// summary: List the repos owned by the given user
	// produces:
	// - application/json
	// parameters:
	// - name: username
	//   in: path
	//   description: username of the user whose owned repos are to be listed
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
	//     "$ref": "#/responses/RepositoryList"
	//   default:
	//     "$ref": "#/responses/error"

	listUserRepos(ctx, ctx.ContextUser, "user not found")
}

// ListMyRepos - list the repositories you own or have access to.
func ListMyRepos(ctx *context.APIContext) {
	// swagger:operation GET /user/repos user userCurrentListRepos
	// ---
	// summary: List the repos that the authenticated user owns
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

	opts := repo_model.SearchRepoOptions{
		ListOptions:        utils.GetListOptions(ctx),
		Actor:              ctx.Doer,
		OwnerID:            ctx.Doer.ID,
		Private:            ctx.IsSigned,
		IncludeDescription: true,
	}

	repos, count, err := repo_model.SearchRepository(ctx, opts)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	results := make([]*api.Repository, len(repos))
	for i, repo := range repos {
		if err = repo.LoadOwner(ctx); err != nil {
			ctx.APIErrorInternal(err)
			return
		}
		permission, err := access_model.GetDoerRepoPermission(ctx, repo, ctx.Doer)
		if err != nil {
			ctx.APIErrorInternal(err)
			return
		}
		results[i] = convert.ToRepo(ctx, repo, permission)
	}

	ctx.SetLinkHeader(count, opts.ListOptions.PageSize)
	ctx.SetTotalCountHeader(count)
	ctx.JSON(http.StatusOK, &results)
}

// ListOrgRepos - list the repositories of an organization.
func ListOrgRepos(ctx *context.APIContext) {
	// swagger:operation GET /orgs/{org}/repos organization orgListRepos
	// ---
	// summary: List an organization's repos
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
	//     "$ref": "#/responses/RepositoryList"
	//   default:
	//     "$ref": "#/responses/error"

	listUserRepos(ctx, ctx.Org.Organization.AsUser(), "not found")
}
