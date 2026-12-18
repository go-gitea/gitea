// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package shared

import (
	"net/http"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/container"
	api "gitea.dev/modules/structs"
	"gitea.dev/routers/api/v1/utils"
	"gitea.dev/services/context"
	"gitea.dev/services/convert"
)

// ListScopedWorkflowSources lists the scoped workflow sources of ownerID, 0 for the instance-level sources
func ListScopedWorkflowSources(ctx *context.APIContext, ownerID int64) {
	sources, total, err := db.FindAndCount[actions_model.ActionScopedWorkflowSource](ctx, actions_model.FindScopedWorkflowSourceOpts{
		ListOptions: utils.GetListOptions(ctx),
		OwnerIDs:    []int64{ownerID},
	})
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	repoIDs := container.FilterSlice(sources, func(source *actions_model.ActionScopedWorkflowSource) (int64, bool) { return source.SourceRepoID, true })
	repos, err := repo_model.GetRepositoriesMapByIDs(ctx, repoIDs)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}

	res := &api.ActionScopedWorkflowSourcesResponse{TotalCount: total, Entries: make([]*api.ActionScopedWorkflowSource, len(sources))}
	for i, source := range sources {
		repo := repos[source.SourceRepoID]
		permission, err := access_model.GetDoerRepoPermission(ctx, repo, ctx.Doer)
		if err != nil {
			ctx.APIErrorInternal(err)
			return
		}
		res.Entries[i] = &api.ActionScopedWorkflowSource{Repository: convert.ToRepo(ctx, repo, permission)}
	}
	ctx.SetTotalCountHeader(total)
	ctx.JSON(http.StatusOK, res)
}

// AddScopedWorkflowSource registers the repository of the path as a scoped workflow source of ownerID, doing nothing if it already is one
func AddScopedWorkflowSource(ctx *context.APIContext, ownerID int64) {
	repo := getScopedWorkflowSourceRepo(ctx, ownerID)
	if ctx.Written() {
		return
	}
	if err := actions_model.AddScopedWorkflowSource(ctx, ownerID, repo.ID); err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.Status(http.StatusNoContent)
}

// RemoveScopedWorkflowSource unregisters the repository of the path as a scoped workflow source of ownerID
func RemoveScopedWorkflowSource(ctx *context.APIContext, ownerID int64) {
	repo := getScopedWorkflowSourceRepo(ctx, ownerID)
	if ctx.Written() {
		return
	}
	if _, err := actions_model.GetScopedWorkflowSource(ctx, ownerID, repo.ID); err != nil {
		ctx.APIErrorAuto(err)
		return
	}
	if err := actions_model.RemoveScopedWorkflowSource(ctx, ownerID, repo.ID); err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.Status(http.StatusNoContent)
}

// getScopedWorkflowSourceRepo resolves the path's repository: an owner-level source must be one of the owner's repositories, an instance-level one can be any
func getScopedWorkflowSourceRepo(ctx *context.APIContext, ownerID int64) *repo_model.Repository {
	var repo *repo_model.Repository
	var err error
	if ownerID == 0 {
		repo, err = repo_model.GetRepositoryByOwnerAndName(ctx, ctx.PathParam("owner"), ctx.PathParam("repo"))
	} else {
		repo, err = repo_model.GetRepositoryByName(ctx, ownerID, ctx.PathParam("repo"))
	}
	if err != nil {
		ctx.APIErrorAuto(err)
		return nil
	}
	return repo
}
