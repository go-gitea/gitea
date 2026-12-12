// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"fmt"
	"net/http"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	project_model "gitea.dev/models/project"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/modules/templates"
	"gitea.dev/routers/web/shared/issue"
	project_shared "gitea.dev/routers/web/shared/project"
	shared_user "gitea.dev/routers/web/shared/user"
	"gitea.dev/services/context"
	project_service "gitea.dev/services/projects"

	"xorm.io/builder"
)

const (
	tplProjects         templates.TplName = "org/projects/list"
	tplProjectsNew      templates.TplName = "org/projects/new"
	tplProjectsView     templates.TplName = "org/projects/view"
	tplProjectWorkflows templates.TplName = "org/projects/workflows"
)

// Projects renders the home page of projects
func Projects(ctx *context.Context) {
	project_shared.ListProjects(ctx, canWriteProjects(ctx), tplProjects)
}

func canWriteProjects(ctx *context.Context) bool {
	if ctx.ContextUser.IsOrganization() {
		return ctx.Org.CanWriteAnyRepoUnit(ctx, unit.TypeProjects)
	}
	return ctx.Doer != nil && ctx.ContextUser.ID == ctx.Doer.ID
}

// RenderNewProject render creating a project page
func RenderNewProject(ctx *context.Context) {
	project_shared.RenderNewProject(ctx, canWriteProjects(ctx), tplProjectsNew)
}

// NewProjectPost creates a new project
func NewProjectPost(ctx *context.Context) {
	project_shared.NewProjectPost(ctx, canWriteProjects(ctx), tplProjectsNew)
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
	project_shared.RenderEditProject(ctx, canWriteProjects(ctx), tplProjectsNew)
}

// EditProjectPost response for editing a project
func EditProjectPost(ctx *context.Context) {
	project_shared.EditProjectPost(ctx, canWriteProjects(ctx), tplProjectsNew)
}

// ViewProject renders the project with board view for a project
func ViewProject(ctx *context.Context) {
	project, err := project_model.GetProjectByIDAndOwner(ctx, ctx.PathParamInt64("id"), ctx.ContextUser.ID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if err := project.LoadOwner(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	columns, err := project_model.GetColumns(ctx, project.ID, db.ListOptionsAll)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	preparedLabelFilter := issue.PrepareFilterIssueLabels(ctx, project.RepoID, project.Owner)
	if ctx.Written() {
		return
	}
	assigneeID := ctx.FormString("assignee")
	milestoneID := ctx.FormInt64("milestone")

	// Prepare milestone IDs for filtering
	var milestoneIDs []int64
	if milestoneID > 0 {
		milestoneIDs = []int64{milestoneID}
	} else if milestoneID == db.NoConditionID {
		milestoneIDs = []int64{db.NoConditionID}
	}

	opts := issues_model.IssuesOptions{
		LabelIDs:     preparedLabelFilter.SelectedLabelIDs,
		AssigneeID:   assigneeID,
		MilestoneIDs: milestoneIDs,
		Owner:        project.Owner,
	}
	if ctx.Doer != nil {
		opts.Doer = ctx.Doer
	} else {
		opts.AllPublic = true
	}

	issuesMap, err := project_service.LoadIssuesFromProject(ctx, project, &opts)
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

	// TODO: Add option to filter also by repository specific labels
	labels, err := issues_model.GetLabelsByOrgID(ctx, project.OwnerID, "", db.ListOptions{})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	// Get the exclusive scope for every label ID
	labelExclusiveScopes := make([]string, len(preparedLabelFilter.SelectedLabelIDs))
	for i, labelID := range preparedLabelFilter.SelectedLabelIDs {
		for _, label := range labels {
			if label.ID == labelID || label.ID == -labelID {
				labelExclusiveScopes[i] = label.ExclusiveScope()
				break
			}
		}
	}

	for _, l := range labels {
		l.LoadSelectedLabelsAfterClick(preparedLabelFilter.SelectedLabelIDs, labelExclusiveScopes)
	}
	ctx.Data["Labels"] = labels
	ctx.Data["NumLabels"] = len(labels)

	// Get milestones for filtering
	// For organization projects, we need to get milestones from all repos the user has access to
	var milestones issues_model.MilestoneList
	if project.RepoID > 0 {
		// Repo-specific project
		milestones, err = db.Find[issues_model.Milestone](ctx, issues_model.FindMilestoneOptions{
			RepoID: project.RepoID,
		})
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	} else {
		// Organization-wide project - get milestones from all organization repos
		// but only from repositories the current user can access.
		// Use RepoCond with a subquery to avoid materializing all repo IDs in memory
		// which can hit SQL parameter limits for orgs with many repos.
		accessCond := repo_model.AccessibleRepositoryCondition(ctx.Doer, unit.TypeIssues)
		repoCond := builder.And(
			builder.Eq{"owner_id": project.OwnerID},
			accessCond,
		)
		milestones, err = db.Find[issues_model.Milestone](ctx, issues_model.FindMilestoneOptions{
			RepoCond:  repoCond,
			ProjectID: project.ID,
		})
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}

	openMilestones, closedMilestones := milestones.SplitByOpenClosed()
	ctx.Data["OpenMilestones"] = openMilestones
	ctx.Data["ClosedMilestones"] = closedMilestones
	ctx.Data["MilestoneID"] = milestoneID

	// Get assignees.
	assigneeUsers, err := project_service.LoadIssuesAssigneesForProject(ctx, project.ID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Assignees"] = shared_user.MakeSelfOnTop(ctx.Doer, assigneeUsers)
	ctx.Data["AssigneeID"] = assigneeID

	project.RenderedContent = templates.NewRenderUtils(ctx).MarkdownToHtml(project.Description)
	ctx.Data["LinkedPRs"] = linkedPrsMap
	ctx.Data["PageIsViewProjects"] = true
	ctx.Data["CanWriteProjects"] = canWriteProjects(ctx)
	ctx.Data["Project"] = project
	ctx.Data["IssuesMap"] = issuesMap
	ctx.Data["Columns"] = columns
	ctx.Data["Title"] = fmt.Sprintf("%s - %s", project.Title, ctx.ContextUser.DisplayName())

	if _, err := shared_user.RenderUserOrgHeader(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.HTML(http.StatusOK, tplProjectsView)
}

// ProjectWorkflows renders the workflows page of an owner-level project
func ProjectWorkflows(ctx *context.Context) {
	if _, err := shared_user.RenderUserOrgHeader(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["PageIsViewProjects"] = true
	project_shared.RenderWorkflows(ctx, canWriteProjects(ctx), tplProjectWorkflows)
}
