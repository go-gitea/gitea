// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"errors"
	"net/http"
	"slices"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/perm"
	project_model "gitea.dev/models/project"
	"gitea.dev/models/renderhelper"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/modules/log"
	"gitea.dev/modules/markup/markdown"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/util"
	"gitea.dev/routers/web/shared/issue"
	project_shared "gitea.dev/routers/web/shared/project"
	shared_user "gitea.dev/routers/web/shared/user"
	"gitea.dev/services/context"
	issue_service "gitea.dev/services/issue"
	project_service "gitea.dev/services/projects"
)

const (
	tplProjects         templates.TplName = "repo/projects/list"
	tplProjectsNew      templates.TplName = "repo/projects/new"
	tplProjectsView     templates.TplName = "repo/projects/view"
	tplProjectWorkflows templates.TplName = "repo/projects/workflows"
)

// MustEnableRepoProjects check if repo projects are enabled in settings
func MustEnableRepoProjects(ctx *context.Context) {
	if unit.TypeProjects.UnitGlobalDisabled() {
		ctx.NotFound()
		return
	}

	if ctx.Repo.Repository != nil {
		projectsUnit := ctx.Repo.Repository.MustGetUnit(ctx, unit.TypeProjects)
		if !ctx.Repo.Permission.CanRead(unit.TypeProjects) || !projectsUnit.ProjectsConfig().IsProjectsAllowed(repo_model.ProjectsModeRepo) {
			ctx.NotFound()
			return
		}
	}
}

// Projects renders the home page of projects
func Projects(ctx *context.Context) {
	project_shared.ListProjects(ctx, ctx.Repo.Permission.CanWrite(unit.TypeProjects), tplProjects)
}

// RenderNewProject render creating a project page
func RenderNewProject(ctx *context.Context) {
	project_shared.RenderNewProject(ctx, ctx.Repo.Permission.CanWrite(unit.TypeProjects), tplProjectsNew)
}

// NewProjectPost creates a new project
func NewProjectPost(ctx *context.Context) {
	project_shared.NewProjectPost(ctx, ctx.Repo.Permission.CanWrite(unit.TypeProjects), tplProjectsNew)
}

// ChangeProjectStatus updates the status of a project between "open" and "close"
func ChangeProjectStatus(ctx *context.Context) {
	project_shared.ChangeProjectStatus(ctx)
}

// DeleteProject delete a project
func DeleteProject(ctx *context.Context) {
	project_shared.DeleteProject(ctx)
}

// RenderEditProject allows a project to be edited
func RenderEditProject(ctx *context.Context) {
	project_shared.RenderEditProject(ctx, ctx.Repo.Permission.CanWrite(unit.TypeProjects), tplProjectsNew)
}

// EditProjectPost response for editing a project
func EditProjectPost(ctx *context.Context) {
	project_shared.EditProjectPost(ctx, ctx.Repo.Permission.CanWrite(unit.TypeProjects), tplProjectsNew)
}

// ViewProject renders the project with board view
func ViewProject(ctx *context.Context) {
	project, err := project_model.GetProjectByID(ctx, ctx.PathParamInt64("id"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if project.RepoID != ctx.Repo.Repository.ID {
		ctx.NotFound()
		return
	}

	columns, err := project_model.GetColumns(ctx, project.ID, db.ListOptionsAll)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	preparedLabelFilter := issue.PrepareFilterIssueLabels(ctx, ctx.Repo.Repository.ID, ctx.Repo.Owner)
	if ctx.Written() {
		return
	}

	assigneeID := ctx.FormString("assignee")
	milestoneID := ctx.FormInt64("milestone")

	var milestoneIDs []int64
	if milestoneID > 0 {
		milestoneIDs = []int64{milestoneID}
	} else if milestoneID == db.NoConditionID {
		milestoneIDs = []int64{db.NoConditionID}
	}

	issuesMap, err := project_service.LoadIssuesFromProject(ctx, project, &issues_model.IssuesOptions{
		RepoIDs:      []int64{ctx.Repo.Repository.ID},
		LabelIDs:     preparedLabelFilter.SelectedLabelIDs,
		AssigneeID:   assigneeID,
		MilestoneIDs: milestoneIDs,
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	for _, column := range columns {
		column.NumIssues = int64(len(issuesMap[column.ID]))
	}

	project_shared.LoadBoardImageAttachments(ctx, project, issuesMap)

	linkedPrsMap, err := project_service.LoadLinkedPullRequests(ctx, issuesMap, ctx.Doer)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["LinkedPRs"] = linkedPrsMap

	labels, err := issues_model.GetLabelsByRepoID(ctx, project.RepoID, "", db.ListOptions{})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if ctx.Repo.Owner.IsOrganization() {
		orgLabels, err := issues_model.GetLabelsByOrgID(ctx, ctx.Repo.Owner.ID, "", db.ListOptions{})
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}

		labels = append(labels, orgLabels...)
	}

	// Get the exclusive scope for every label ID
	labelExclusiveScopes := make([]string, 0, len(preparedLabelFilter.SelectedLabelIDs))
	for _, labelID := range preparedLabelFilter.SelectedLabelIDs {
		foundExclusiveScope := false
		for _, label := range labels {
			if label.ID == labelID || label.ID == -labelID {
				labelExclusiveScopes = append(labelExclusiveScopes, label.ExclusiveScope())
				foundExclusiveScope = true
				break
			}
		}
		if !foundExclusiveScope {
			labelExclusiveScopes = append(labelExclusiveScopes, "")
		}
	}

	for _, l := range labels {
		l.LoadSelectedLabelsAfterClick(preparedLabelFilter.SelectedLabelIDs, labelExclusiveScopes)
	}
	ctx.Data["Labels"] = labels
	ctx.Data["NumLabels"] = len(labels)

	// Get assignees.
	assigneeUsers, err := repo_model.GetRepoAssignees(ctx, ctx.Repo.Repository)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Assignees"] = shared_user.MakeSelfOnTop(ctx.Doer, assigneeUsers)
	ctx.Data["AssigneeID"] = assigneeID

	renderMilestones(ctx, project.ID)
	if ctx.Written() {
		return
	}
	ctx.Data["MilestoneID"] = milestoneID

	rctx := renderhelper.NewRenderContextRepoComment(ctx, ctx.Repo.Repository)
	project.RenderedContent, err = markdown.RenderString(rctx, project.Description)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.Data["Title"] = project.Title
	ctx.Data["IsProjectsPage"] = true
	ctx.Data["CanWriteProjects"] = ctx.Repo.Permission.CanWrite(unit.TypeProjects)
	ctx.Data["Project"] = project
	ctx.Data["IssuesMap"] = issuesMap
	ctx.Data["Columns"] = columns

	ctx.HTML(http.StatusOK, tplProjectsView)
}

// ProjectWorkflows renders the workflows page of a repository project
func ProjectWorkflows(ctx *context.Context) {
	ctx.Data["IsProjectsPage"] = true
	project_shared.RenderWorkflows(ctx, ctx.Repo.Permission.CanWrite(unit.TypeProjects) && !ctx.Repo.Repository.IsArchived, tplProjectWorkflows)
}

// UpdateIssueProject change an issue's project
func UpdateIssueProject(ctx *context.Context) {
	issues := getActionIssues(ctx, perm.AccessModeWrite)
	if ctx.Written() {
		return
	}

	if err := issues.LoadProjects(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if _, err := issues.LoadRepositories(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	projectIDs := ctx.FormStringInt64s("id")
	var failedIssues []int64
	for _, issue := range issues {
		if err := issue_service.AssignOrRemoveProjects(ctx, issue, ctx.Doer, projectIDs); err != nil {
			if errors.Is(err, util.ErrPermissionDenied) {
				failedIssues = append(failedIssues, issue.ID)
				continue
			}
			ctx.ServerErrorAuto(err)
			return
		}
	}

	if len(failedIssues) > 0 {
		log.Warn("Failed to assign projects to %d issues due to permission denied: %v", len(failedIssues), failedIssues)
	}

	ctx.JSONOK()
}

// UpdateIssueProjectColumn moves an issue to a different column within its project
func UpdateIssueProjectColumn(ctx *context.Context) {
	issue, err := issues_model.GetIssueByRepoID(ctx, ctx.Repo.Repository.ID, ctx.FormInt64("issue_id"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if !ctx.Repo.Permission.CanWriteIssuesOrPulls(issue.IsPull) {
		ctx.NotFound()
		return
	}
	column, err := project_model.GetColumn(ctx, ctx.FormInt64("id"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if err := issue.LoadProjects(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	// it must make sure the requested column is in this issue's projects
	if !slices.ContainsFunc(issue.Projects, func(p *project_model.Project) bool { return p.ID == column.ProjectID }) {
		ctx.NotFound()
		return
	}

	if err := project_service.MoveIssueToColumn(ctx, ctx.Doer, issue, column, optional.None[int64]()); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.JSONOK()
}
