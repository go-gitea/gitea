// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package project

import (
	"net/http"
	"strings"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	project_model "gitea.dev/models/project"
	"gitea.dev/models/renderhelper"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/jsonlimit"
	"gitea.dev/modules/markup/markdown"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/web"
	shared_user "gitea.dev/routers/web/shared/user"
	"gitea.dev/services/audit"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
	project_service "gitea.dev/services/projects"
)

func isRepoScope(ctx *context.Context) bool {
	return ctx.Repo != nil && ctx.Repo.Repository != nil
}

func projectListLink(ctx *context.Context) string {
	if isRepoScope(ctx) {
		return ctx.Repo.RepoLink + "/projects"
	}
	return ctx.ContextUser.HomeLink() + "/-/projects"
}

func projectItemLink(ctx *context.Context, id int64) string {
	if isRepoScope(ctx) {
		return project_model.ProjectLinkForRepo(ctx.Repo.Repository, id)
	}
	return project_model.ProjectLinkForOrg(ctx.ContextUser, id)
}

func projectAuditTarget(ctx *context.Context) any {
	if isRepoScope(ctx) {
		return ctx.Repo.Repository
	}
	return ctx.ContextUser
}

// ListProjects renders the projects list page for either a repository or an owner (org/user).
func ListProjects(ctx *context.Context, canWrite bool, tpl templates.TplName) {
	isRepo := isRepoScope(ctx)
	if !isRepo {
		if _, err := shared_user.RenderUserOrgHeader(ctx); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}
	ctx.Data["Title"] = ctx.Tr("repo.projects")

	sortType := ctx.FormTrim("sort")
	isShowClosed := strings.ToLower(ctx.FormTrim("state")) == "closed"
	keyword := ctx.FormTrim("q")
	page := max(ctx.FormInt("page"), 1)

	searchOpts := project_model.SearchOptions{
		ListOptions: db.ListOptions{
			Page:     page,
			PageSize: setting.UI.IssuePagingNum,
		},
		IsClosed: optional.Some(isShowClosed),
		OrderBy:  project_model.GetSearchOrderByBySortType(sortType),
		Title:    keyword,
	}
	if isRepo {
		searchOpts.RepoID = ctx.Repo.Repository.ID
		searchOpts.Type = project_model.TypeRepository
	} else {
		searchOpts.OwnerID = ctx.ContextUser.ID
		if ctx.ContextUser.IsOrganization() {
			searchOpts.Type = project_model.TypeOrganization
		} else {
			searchOpts.Type = project_model.TypeIndividual
		}
	}

	projects, total, err := db.FindAndCount[project_model.Project](ctx, searchOpts)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if err := project_service.LoadIssueNumbersForProjects(ctx, projects, ctx.Doer); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	if isRepo {
		ctx.Data["OpenCount"] = ctx.Repo.Repository.NumOpenProjects
		ctx.Data["ClosedCount"] = ctx.Repo.Repository.NumClosedProjects
		rctx := renderhelper.NewRenderContextRepoComment(ctx, ctx.Repo.Repository)
		for i := range projects {
			projects[i].RenderedContent, err = markdown.RenderString(rctx, projects[i].Description)
			if err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
		}
		ctx.Data["IsProjectsPage"] = true
	} else {
		opTotal, err := db.Count[project_model.Project](ctx, project_model.SearchOptions{
			OwnerID:  ctx.ContextUser.ID,
			IsClosed: optional.Some(!isShowClosed),
			Type:     searchOpts.Type,
		})
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		if isShowClosed {
			ctx.Data["OpenCount"] = opTotal
			ctx.Data["ClosedCount"] = total
		} else {
			ctx.Data["OpenCount"] = total
			ctx.Data["ClosedCount"] = opTotal
		}
		renderUtils := templates.NewRenderUtils(ctx)
		for _, project := range projects {
			project.RenderedContent = renderUtils.MarkdownToHtml(project.Description)
		}
		ctx.Data["PageIsViewProjects"] = true
	}

	ctx.Data["Projects"] = projects
	if isShowClosed {
		ctx.Data["State"] = "closed"
	} else {
		ctx.Data["State"] = "open"
	}

	ctx.Data["Page"] = context.NewPagerBuilder(ctx).TotalCount(total).PerPageLimit(setting.UI.IssuePagingNum).CurPage(page).Build()
	ctx.Data["CanWriteProjects"] = canWrite
	ctx.Data["IsShowClosed"] = isShowClosed
	ctx.Data["SortType"] = sortType

	ctx.HTML(http.StatusOK, tpl)
}

// RenderNewProject renders the create-project page for either a repository or an owner.
func RenderNewProject(ctx *context.Context, canWrite bool, tpl templates.TplName) {
	ctx.Data["Title"] = ctx.Tr("repo.projects.new")
	ctx.Data["TemplateConfigs"] = project_model.GetTemplateConfigs()
	ctx.Data["CardTypes"] = project_model.GetCardConfig()
	ctx.Data["CanWriteProjects"] = canWrite
	ctx.Data["CancelLink"] = projectListLink(ctx)
	if !isRepoScope(ctx) {
		ctx.Data["PageIsViewProjects"] = true
		ctx.Data["HomeLink"] = ctx.ContextUser.HomeLink()
		if _, err := shared_user.RenderUserOrgHeader(ctx); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}
	ctx.HTML(http.StatusOK, tpl)
}

// NewProjectPost creates a new project for either a repository or an owner.
func NewProjectPost(ctx *context.Context, canWrite bool, tpl templates.TplName) {
	form := web.GetForm[*forms.CreateProjectForm](ctx)
	ctx.Data["Title"] = ctx.Tr("repo.projects.new")
	isRepo := isRepoScope(ctx)
	if !isRepo {
		if _, err := shared_user.RenderUserOrgHeader(ctx); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}
	if ctx.HasError() {
		RenderNewProject(ctx, canWrite, tpl)
		return
	}

	newProject := &project_model.Project{
		Title:        form.Title,
		Description:  form.Content,
		CreatorID:    ctx.Doer.ID,
		TemplateType: form.TemplateType,
		CardType:     form.CardType,
	}
	if isRepo {
		newProject.RepoID = ctx.Repo.Repository.ID
		newProject.Type = project_model.TypeRepository
	} else {
		newProject.OwnerID = ctx.ContextUser.ID
		if ctx.ContextUser.IsOrganization() {
			newProject.Type = project_model.TypeOrganization
		} else {
			newProject.Type = project_model.TypeIndividual
		}
	}

	if err := project_model.NewProject(ctx, newProject); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	audit.Record(ctx, audit_model.ProjectCreate, projectAuditTarget(ctx), "project", newProject.Title, "project_id", newProject.ID)

	ctx.Flash.Success(ctx.Tr("repo.projects.create_success", form.Title))
	ctx.Redirect(projectListLink(ctx))
}

// ChangeProjectStatus updates the status of a project between "open" and "close".
func ChangeProjectStatus(ctx *context.Context) {
	var toClose bool
	switch ctx.PathParam("action") {
	case "open":
		toClose = false
	case "close":
		toClose = true
	default:
		ctx.JSONRedirect(projectListLink(ctx))
		return
	}

	project := findProject(ctx)
	if ctx.Written() {
		return
	}
	if err := project_model.ChangeProjectStatus(ctx, project, toClose); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	audit.Record(ctx, audit_model.ProjectUpdate, projectAuditTarget(ctx), "project", project.Title, "project_id", project.ID)
	ctx.JSONRedirect(projectItemLink(ctx, project.ID))
}

// DeleteProject deletes a project for either a repository or an owner.
func DeleteProject(ctx *context.Context) {
	p := findProject(ctx)
	if ctx.Written() {
		return
	}

	if err := project_service.DeleteProject(ctx, p.ID); err != nil {
		ctx.Flash.Error("DeleteProject: " + err.Error())
	} else {
		audit.Record(ctx, audit_model.ProjectDelete, projectAuditTarget(ctx), "project", p.Title, "project_id", p.ID)
		ctx.Flash.Success(ctx.Tr("repo.projects.deletion_success"))
	}

	ctx.JSONRedirect(projectListLink(ctx))
}

// RenderEditProject renders the edit-project page for either a repository or an owner.
func RenderEditProject(ctx *context.Context, canWrite bool, tpl templates.TplName) {
	ctx.Data["Title"] = ctx.Tr("repo.projects.edit")
	ctx.Data["PageIsEditProjects"] = true
	ctx.Data["CanWriteProjects"] = canWrite
	ctx.Data["CardTypes"] = project_model.GetCardConfig()
	if !isRepoScope(ctx) {
		ctx.Data["PageIsViewProjects"] = true
		ctx.Data["HomeLink"] = ctx.ContextUser.HomeLink()
		if _, err := shared_user.RenderUserOrgHeader(ctx); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}

	p := findProject(ctx)
	if ctx.Written() {
		return
	}

	ctx.Data["projectID"] = p.ID
	ctx.Data["title"] = p.Title
	ctx.Data["content"] = p.Description
	ctx.Data["card_type"] = p.CardType
	ctx.Data["redirect"] = ctx.FormString("redirect")
	ctx.Data["CancelLink"] = projectItemLink(ctx, p.ID)

	ctx.HTML(http.StatusOK, tpl)
}

// EditProjectPost updates an existing project for either a repository or an owner.
func EditProjectPost(ctx *context.Context, canWrite bool, tpl templates.TplName) {
	form := web.GetForm[*forms.CreateProjectForm](ctx)
	projectID := ctx.PathParamInt64("id")

	ctx.Data["Title"] = ctx.Tr("repo.projects.edit")
	ctx.Data["PageIsEditProjects"] = true
	ctx.Data["CanWriteProjects"] = canWrite
	ctx.Data["CardTypes"] = project_model.GetCardConfig()
	ctx.Data["CancelLink"] = projectItemLink(ctx, projectID)
	if !isRepoScope(ctx) {
		ctx.Data["PageIsViewProjects"] = true
		if _, err := shared_user.RenderUserOrgHeader(ctx); err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}

	if ctx.HasError() {
		ctx.HTML(http.StatusOK, tpl)
		return
	}

	p := findProject(ctx)
	if ctx.Written() {
		return
	}

	p.Title = form.Title
	p.Description = form.Content
	p.CardType = form.CardType
	if err := project_model.UpdateProject(ctx, p); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	audit.Record(ctx, audit_model.ProjectUpdate, projectAuditTarget(ctx), "project", p.Title, "project_id", p.ID)

	ctx.Flash.Success(ctx.Tr("repo.projects.edit_success", p.Title))
	if ctx.FormString("redirect") == "project" {
		ctx.Redirect(p.Link(ctx))
	} else {
		ctx.Redirect(projectListLink(ctx))
	}
}

// LoadBoardImageAttachments loads the latest image attachments for all issues on a project board in a single query.
func LoadBoardImageAttachments(ctx *context.Context, project *project_model.Project, issuesMap map[int64]issues_model.IssueList) {
	if project.CardType == project_model.CardTypeTextOnly {
		return
	}
	var issueIDs []int64
	for _, issuesList := range issuesMap {
		for _, issue := range issuesList {
			issueIDs = append(issueIDs, issue.ID)
		}
	}
	issuesAttachmentMap, err := repo_model.GetAttachmentsByIssueIDsImagesLatest(ctx, issueIDs)
	if err != nil {
		issuesAttachmentMap = make(map[int64][]*repo_model.Attachment)
	}
	ctx.Data["issuesAttachmentMap"] = issuesAttachmentMap
}

// findProject loads the "id" path param, scoped to whichever owner the route assigned:
// anyone else's ID reads as not found. Write permission is enforced by the route.
func findProject(ctx *context.Context) *project_model.Project {
	var project *project_model.Project
	var err error
	if ctx.Repo != nil && ctx.Repo.Repository != nil {
		project, err = project_model.GetProjectForRepoByID(ctx, ctx.Repo.Repository.ID, ctx.PathParamInt64("id"))
	} else {
		project, err = project_model.GetProjectByIDAndOwner(ctx, ctx.PathParamInt64("id"), ctx.ContextUser.ID)
	}
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil
	}
	return project
}

func findColumn(ctx *context.Context) (*project_model.Project, *project_model.Column) {
	project := findProject(ctx)
	if ctx.Written() {
		return nil, nil
	}
	column, err := project_model.GetColumnByIDAndProjectID(ctx, ctx.PathParamInt64("columnID"), project.ID)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil, nil
	}
	return project, column
}

func MoveColumns(ctx *context.Context) {
	project := findProject(ctx)
	if ctx.Written() {
		return
	}

	type movedColumnsForm struct {
		Columns []struct {
			ColumnID int64 `json:"columnID"`
			Sorting  int64 `json:"sorting"`
		} `json:"columns"`
	}

	form := &movedColumnsForm{}
	if err := jsonlimit.DecodeFromRequest(ctx.Resp, ctx.Req, 10*1024*1024, &form); err != nil {
		ctx.JSONError("invalid request body")
		return
	}

	sortedColumnIDs := make(map[int64]int64)
	for _, column := range form.Columns {
		sortedColumnIDs[column.Sorting] = column.ColumnID
	}

	if err := project_model.MoveColumnsOnProject(ctx, project, sortedColumnIDs); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.JSONOK()
}

func AddColumnToProjectPost(ctx *context.Context) {
	form := web.GetForm[*forms.EditProjectColumnForm](ctx)
	project := findProject(ctx)
	if ctx.Written() {
		return
	}

	if err := project_model.NewColumn(ctx, &project_model.Column{
		ProjectID: project.ID,
		Title:     form.Title,
		Color:     form.Color,
		CreatorID: ctx.Doer.ID,
	}); err != nil {
		ctx.JSONErrorAuto(err)
		return
	}

	ctx.JSONOK()
}

func EditProjectColumn(ctx *context.Context) {
	form := web.GetForm[*forms.EditProjectColumnForm](ctx)
	_, column := findColumn(ctx)
	if ctx.Written() {
		return
	}

	if form.Title != "" {
		column.Title = form.Title
	}
	column.Color = form.Color
	if form.Sorting != 0 {
		column.Sorting = form.Sorting
	}

	if err := project_model.UpdateColumn(ctx, column); err != nil {
		ctx.JSONErrorAuto(err)
		return
	}

	ctx.JSONOK()
}

func DeleteProjectColumn(ctx *context.Context) {
	_, column := findColumn(ctx)
	if ctx.Written() {
		return
	}

	if err := project_model.DeleteColumnByID(ctx, column.ID); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.JSONOK()
}

func SetDefaultProjectColumn(ctx *context.Context) {
	project, column := findColumn(ctx)
	if ctx.Written() {
		return
	}

	if err := project_model.SetDefaultColumn(ctx, project.ID, column.ID); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.JSONOK()
}

func MoveIssues(ctx *context.Context) {
	project, column := findColumn(ctx)
	if ctx.Written() {
		return
	}

	form := &struct {
		IssueID     int64 `json:"issueID"`
		PrevIssueID int64 `json:"prevIssueID"`
	}{}
	if err := jsonlimit.DecodeFromRequest(ctx.Resp, ctx.Req, 10*1024*1024, form); err != nil {
		ctx.JSONError("invalid request body")
		return
	}

	issue, err := issues_model.GetIssueByID(ctx, form.IssueID)
	if err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	if err = issue.LoadRepo(ctx); err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	if !project.CanBeAccessedByOwnerRepo(issue.Repo.OwnerID, issue.Repo) {
		ctx.JSONError("Some issue's repoID is not equal to project's repoID")
		return
	}
	if err = project_service.MoveIssueAfter(ctx, ctx.Doer, column, issue, form.PrevIssueID); err != nil {
		ctx.JSONErrorAuto(err)
		return
	}

	ctx.JSONOK()
}
