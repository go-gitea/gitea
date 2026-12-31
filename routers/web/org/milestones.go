// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package org

import (
	"net/http"
	"net/url"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/routers/common"
	shared_user "gitea.dev/routers/web/shared/user"
	"gitea.dev/services/context"
	"gitea.dev/services/forms"
)

const (
	tplOrgMilestones      templates.TplName = "org/milestones/list"
	tplOrgMilestoneNew    templates.TplName = "org/milestones/new"
	tplOrgMilestoneIssues templates.TplName = "org/milestones/view"
)

func renderOrgMilestoneHeader(ctx *context.Context) bool {
	if _, err := shared_user.RenderUserOrgHeader(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return false
	}
	ctx.Data["PageIsOrgMilestones"] = true
	return true
}

// Milestones renders the organization's milestones page
func Milestones(ctx *context.Context) {
	if !renderOrgMilestoneHeader(ctx) {
		return
	}
	ctx.Data["Title"] = ctx.Tr("repo.milestones")

	isShowClosed := ctx.FormString("state") == "closed"
	sortType := ctx.FormString("sort")
	keyword := ctx.FormTrim("q")
	page := max(ctx.FormInt("page"), 1)

	miles, total, err := db.FindAndCount[issues_model.Milestone](ctx, issues_model.FindMilestoneOptions{
		ListOptions: db.ListOptions{
			Page:     page,
			PageSize: setting.UI.IssuePagingNum,
		},
		OrgID:    ctx.ContextUser.ID,
		IsClosed: optional.Some(isShowClosed),
		SortType: sortType,
		Name:     keyword,
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	openCount, err := db.Count[issues_model.Milestone](ctx, issues_model.FindMilestoneOptions{
		OrgID:    ctx.ContextUser.ID,
		IsClosed: optional.Some(false),
		Name:     keyword,
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	closedCount, err := db.Count[issues_model.Milestone](ctx, issues_model.FindMilestoneOptions{
		OrgID:    ctx.ContextUser.ID,
		IsClosed: optional.Some(true),
		Name:     keyword,
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["OpenCount"] = openCount
	ctx.Data["ClosedCount"] = closedCount

	renderUtils := templates.NewRenderUtils(ctx)
	for _, m := range miles {
		m.RenderedContent = renderUtils.MarkdownToHtml(m.Content)
	}
	ctx.Data["Milestones"] = miles

	if isShowClosed {
		ctx.Data["State"] = "closed"
	} else {
		ctx.Data["State"] = "open"
	}
	ctx.Data["SortType"] = sortType
	ctx.Data["Keyword"] = keyword
	ctx.Data["IsShowClosed"] = isShowClosed

	pager := context.NewPagerBuilder(ctx).TotalCount(total).PerPageLimit(setting.UI.IssuePagingNum).CurPage(page).Build()
	ctx.Data["Page"] = pager

	ctx.HTML(http.StatusOK, tplOrgMilestones)
}

// NewMilestone renders the create milestone page
func NewMilestone(ctx *context.Context) {
	if !renderOrgMilestoneHeader(ctx) {
		return
	}
	ctx.Data["Title"] = ctx.Tr("repo.milestones.new")
	ctx.Data["PageIsOrgMilestoneNew"] = true
	ctx.HTML(http.StatusOK, tplOrgMilestoneNew)
}

// NewMilestonePost responses for creating an organization milestone
func NewMilestonePost(ctx *context.Context) {
	form := context.GetFetchActionForm[*forms.CreateMilestoneForm](ctx)
	if ctx.Written() {
		return
	}

	deadlineUnix, err := common.ParseDeadlineDateToEndOfDay(form.Deadline)
	if err != nil {
		ctx.JSONErrorWithField(ctx.Tr("repo.milestones.invalid_due_date_format"), "Deadline")
		return
	}

	if err := issues_model.NewMilestone(ctx, &issues_model.Milestone{
		OrgID:        ctx.ContextUser.ID,
		Name:         form.Title,
		Content:      form.Content,
		DeadlineUnix: deadlineUnix,
	}); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.Flash.Success(ctx.Tr("repo.milestones.create_success", form.Title))
	ctx.JSONRedirect(ctx.ContextUser.HomeLink() + "/-/milestones")
}

// EditMilestone renders the edit milestone page
func EditMilestone(ctx *context.Context) {
	if !renderOrgMilestoneHeader(ctx) {
		return
	}
	ctx.Data["Title"] = ctx.Tr("repo.milestones.edit")
	ctx.Data["PageIsEditMilestone"] = true

	m, err := issues_model.GetMilestoneByOrgID(ctx, ctx.ContextUser.ID, ctx.PathParamInt64("id"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["title"] = m.Name
	ctx.Data["content"] = m.Content
	if len(m.DeadlineString) > 0 {
		ctx.Data["deadline"] = m.DeadlineString
	}
	ctx.HTML(http.StatusOK, tplOrgMilestoneNew)
}

// EditMilestonePost responses for editing an organization milestone
func EditMilestonePost(ctx *context.Context) {
	form := context.GetFetchActionForm[*forms.CreateMilestoneForm](ctx)
	if ctx.Written() {
		return
	}

	deadlineUnix, err := common.ParseDeadlineDateToEndOfDay(form.Deadline)
	if err != nil {
		ctx.JSONErrorWithField(ctx.Tr("repo.milestones.invalid_due_date_format"), "Deadline")
		return
	}

	m, err := issues_model.GetMilestoneByOrgID(ctx, ctx.ContextUser.ID, ctx.PathParamInt64("id"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	m.Name = form.Title
	m.Content = form.Content
	m.DeadlineUnix = deadlineUnix
	if err = issues_model.UpdateMilestone(ctx, m, m.IsClosed); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.Flash.Success(ctx.Tr("repo.milestones.edit_success", m.Name))
	ctx.JSONRedirect(ctx.ContextUser.HomeLink() + "/-/milestones")
}

// ChangeMilestoneStatus responses for changing an organization milestone's status
func ChangeMilestoneStatus(ctx *context.Context) {
	var toClose bool
	switch ctx.PathParam("action") {
	case "open":
		toClose = false
	case "close":
		toClose = true
	default:
		ctx.JSONRedirect(ctx.ContextUser.HomeLink() + "/-/milestones")
		return
	}
	id := ctx.PathParamInt64("id")

	if err := issues_model.ChangeMilestoneStatusByOrgIDAndID(ctx, ctx.ContextUser.ID, id, toClose); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.JSONRedirect(ctx.ContextUser.HomeLink() + "/-/milestones?state=" + url.QueryEscape(ctx.PathParam("action")))
}

// DeleteMilestone deletes an organization milestone
func DeleteMilestone(ctx *context.Context) {
	if err := issues_model.DeleteMilestoneByOrgID(ctx, ctx.ContextUser.ID, ctx.FormInt64("id")); err != nil {
		ctx.Flash.Error("DeleteMilestoneByOrgID: " + err.Error())
	} else {
		ctx.Flash.Success(ctx.Tr("repo.milestones.deletion_success"))
	}

	ctx.JSONRedirect(ctx.ContextUser.HomeLink() + "/-/milestones")
}

// MilestoneIssues lists the issues and pull requests of an organization
// milestone across all repositories of the organization
func MilestoneIssues(ctx *context.Context) {
	if !renderOrgMilestoneHeader(ctx) {
		return
	}
	milestone, err := issues_model.GetMilestoneByOrgID(ctx, ctx.ContextUser.ID, ctx.PathParamInt64("id"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	milestone.RenderedContent = templates.NewRenderUtils(ctx).MarkdownToHtml(milestone.Content)

	ctx.Data["Title"] = milestone.Name
	ctx.Data["Milestone"] = milestone

	state := ctx.FormString("state")
	var isClosed optional.Option[bool]
	switch state {
	case "closed":
		isClosed = optional.Some(true)
	case "open":
		isClosed = optional.Some(false)
	default:
		state = "all"
	}
	ctx.Data["State"] = state

	page := max(ctx.FormInt("page"), 1)
	repoIDs, _, err := repo_model.SearchRepositoryIDs(ctx, repo_model.SearchRepoOptions{
		Actor:       ctx.Doer,
		OwnerID:     ctx.ContextUser.ID,
		Private:     true,
		UnitType:    unit.TypeIssues,
		Archived:    optional.Some(false),
		Collaborate: optional.Some(false),
	})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	opts := &issues_model.IssuesOptions{
		Paginator:    &db.ListOptions{Page: page, PageSize: setting.UI.IssuePagingNum},
		RepoIDs:      repoIDs,
		MilestoneIDs: []int64{milestone.ID},
		IsClosed:     isClosed,
		SortType:     "latest",
		Doer:         ctx.Doer,
	}

	var issues issues_model.IssueList
	var total int64
	stats := &issues_model.IssueStats{}
	if len(repoIDs) > 0 {
		issues, err = issues_model.Issues(ctx, opts)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		total, err = issues_model.CountIssues(ctx, opts)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		stats, err = issues_model.GetIssueStats(ctx, &issues_model.IssuesOptions{
			RepoIDs:      repoIDs,
			MilestoneIDs: []int64{milestone.ID},
			Doer:         ctx.Doer,
		})
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
	}

	issueList := issues_model.IssueList(issues)
	if err := issueList.LoadAttributes(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}

	ctx.Data["Issues"] = issueList
	ctx.Data["IssueStats"] = stats
	ctx.Data["CanWriteIssuesOrPulls"] = false

	pager := context.NewPagerBuilder(ctx).TotalCount(total).PerPageLimit(setting.UI.IssuePagingNum).CurPage(page).Build()
	ctx.Data["Page"] = pager

	ctx.HTML(http.StatusOK, tplOrgMilestoneIssues)
}
