// Copyright 2018 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"net/http"
	"slices"
	"strings"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	issue_indexer "gitea.dev/modules/indexer/issues"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/routers/common"
	"gitea.dev/services/context"
	"gitea.dev/services/convert"
)

// getReadableDependency returns the same error for an issue the doer can't read as for a missing one
func getReadableDependency(ctx *context.Context, issueID int64) (*issues_model.Issue, error) {
	dep, err := issues_model.GetIssueByID(ctx, issueID)
	if err != nil {
		return nil, err
	}
	if err := dep.LoadRepo(ctx); err != nil {
		return nil, err
	}
	perm, err := ctx.DoerRepoPermission(dep.Repo)
	if err != nil {
		return nil, err
	}
	if !perm.CanReadIssuesOrPulls(dep.IsPull) {
		return nil, issues_model.ErrIssueNotExist{ID: issueID}
	}
	return dep, nil
}

// respondIssueCandidates searches the issues offered by a dropdown of the issue page, those of the current repository come first
func respondIssueCandidates(ctx *context.Context, opts issue_indexer.SearchOptions, excludedIDs ...int64) {
	opts.Paginator = &db.ListOptions{PageSize: setting.UI.IssuePagingNum + len(excludedIDs)} // the indexers can't exclude issues
	opts.Keyword = strings.TrimPrefix(ctx.FormTrim("q"), "#")                                // the dropdowns show "#42"
	opts.SortBy = issue_indexer.SortByCreatedDesc
	opts.PriorityRepoID = ctx.Repo.Repository.ID
	ids, _, err := issue_indexer.SearchIssues(ctx, &opts)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ids = slices.DeleteFunc(ids, func(id int64) bool { return slices.Contains(excludedIDs, id) })
	issues, err := common.GetSearchedIssues(ctx, ctx.Doer, ids[:min(len(ids), setting.UI.IssuePagingNum)])
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.JSON(http.StatusOK, convert.ToIssueList(ctx, ctx.Doer, issues))
}

// IssueDuplicateCandidates searches the issues that the issue can be closed as a duplicate of
func IssueDuplicateCandidates(ctx *context.Context) {
	issue, err := issues_model.GetIssueByIndex(ctx, ctx.Repo.Repository.ID, ctx.PathParamInt64("index"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if !ctx.Repo.Permission.CanReadIssuesOrPulls(issue.IsPull) {
		ctx.NotFound()
		return
	}
	isPull := optional.Some(false)
	repoIDs, allPublic, err := common.SearchIssuesRepoIDs(ctx, common.SearchIssuesRepoIDsOptions{Doer: ctx.Doer, IsPull: isPull})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	respondIssueCandidates(ctx, issue_indexer.SearchOptions{RepoIDs: repoIDs, AllPublic: allPublic, IsPull: isPull}, issue.ID)
}

// IssueDependencyCandidates searches the open issues and pull requests that can be added as a dependency of the issue
func IssueDependencyCandidates(ctx *context.Context) {
	issue, err := issues_model.GetIssueByIndex(ctx, ctx.Repo.Repository.ID, ctx.PathParamInt64("index"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if !ctx.Repo.CanCreateIssueDependencies(ctx, ctx.Doer, issue.IsPull) {
		ctx.NotFound()
		return
	}

	excludedIDs, err := issues_model.GetLinkedDependencyIssueIDs(ctx, issue.ID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	excludedIDs = append(excludedIDs, issue.ID)

	repoIDs := []int64{ctx.Repo.Repository.ID}
	isPull, _ := common.ParseIssueFilterTypeIsPullWithPermission(ctx.Repo.Permission, "")
	if setting.Service.AllowCrossRepositoryDependencies {
		repoIDs, _, err = common.SearchIssuesRepoIDs(ctx, common.SearchIssuesRepoIDsOptions{
			Doer:      ctx.Doer,
			OwnerName: ctx.Repo.Repository.OwnerName,
			IsPull:    isPull,
		})
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}

	respondIssueCandidates(ctx, issue_indexer.SearchOptions{RepoIDs: repoIDs, IsPull: isPull, IsClosed: optional.Some(false)}, excludedIDs...)
}

// AddDependency adds new dependencies
func AddDependency(ctx *context.Context) {
	issueIndex := ctx.PathParamInt64("index")
	issue, err := issues_model.GetIssueByIndex(ctx, ctx.Repo.Repository.ID, issueIndex)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	// Check if the Repo is allowed to have dependencies
	if !ctx.Repo.CanCreateIssueDependencies(ctx, ctx.Doer, issue.IsPull) {
		ctx.JSONError(ctx.Locale.TrString("error.permission_denied"))
		return
	}

	depID := ctx.FormInt64("newDependency")

	if err = issue.LoadRepo(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	// Dependency
	dep, err := getReadableDependency(ctx, depID)
	if issues_model.IsErrIssueNotExist(err) {
		ctx.JSONError(ctx.Tr("repo.issues.dependency.add_error_dep_issue_not_exist"))
		return
	} else if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	// Check if both issues are in the same repo if cross repository dependencies is not enabled
	if issue.RepoID != dep.RepoID {
		if !setting.Service.AllowCrossRepositoryDependencies {
			ctx.JSONError(ctx.Tr("repo.issues.dependency.add_error_dep_not_same_repo"))
			return
		}
		if issue.Repo.OwnerID != dep.Repo.OwnerID {
			ctx.JSONError(ctx.Tr("repo.issues.dependency.add_error_dep_not_same_owner"))
			return
		}
	}

	// Check if issue and dependency is the same
	if dep.ID == issue.ID {
		ctx.JSONError(ctx.Tr("repo.issues.dependency.add_error_same_issue"))
		return
	}

	err = issues_model.CreateIssueDependency(ctx, ctx.Doer, issue, dep)
	if issues_model.IsErrDependencyExists(err) {
		ctx.JSONError(ctx.Tr("repo.issues.dependency.add_error_dep_exists"))
		return
	} else if issues_model.IsErrCircularDependency(err) {
		ctx.JSONError(ctx.Tr("repo.issues.dependency.add_error_cannot_create_circular"))
		return
	} else if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.JSONOK()
}

// RemoveDependency removes the dependency
func RemoveDependency(ctx *context.Context) {
	issueIndex := ctx.PathParamInt64("index")
	issue, err := issues_model.GetIssueByIndex(ctx, ctx.Repo.Repository.ID, issueIndex)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	// Check if the Repo is allowed to have dependencies
	if !ctx.Repo.CanCreateIssueDependencies(ctx, ctx.Doer, issue.IsPull) {
		ctx.JSONError(ctx.Locale.TrString("error.permission_denied"))
		return
	}

	depID := ctx.FormInt64("removeDependencyID")

	if err = issue.LoadRepo(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	// Dependency Type
	depTypeStr := ctx.Req.PostFormValue("dependencyType")

	var depType issues_model.DependencyType

	switch depTypeStr {
	case "blockedBy":
		depType = issues_model.DependencyTypeBlockedBy
	case "blocking":
		depType = issues_model.DependencyTypeBlocking
	default:
		ctx.JSONError("invalid dependency type")
		return
	}

	// Existing cross-repo dependencies must remain removable even when
	// AllowCrossRepositoryDependencies is disabled, so only enforce that the
	// doer can read the dependency.
	dep, err := getReadableDependency(ctx, depID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	err = issues_model.RemoveIssueDependency(ctx, ctx.Doer, issue, dep, depType)
	if issues_model.IsErrDependencyNotExists(err) {
		ctx.JSONError(ctx.Tr("repo.issues.dependency.add_error_dep_not_exist"))
		return
	} else if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.JSONOK()
}
