// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	"gitea.dev/models/renderhelper"
	security_report_model "gitea.dev/models/security_report"
	"gitea.dev/models/unit"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/base"
	"gitea.dev/modules/container"
	"gitea.dev/modules/markup/markdown"
	"gitea.dev/modules/optional"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/templates"
	"gitea.dev/modules/util"
	"gitea.dev/routers/web/shared/issue"
	"gitea.dev/services/context"
	security_report_service "gitea.dev/services/security_report"
)

const (
	tplSecurityPolicy     templates.TplName = "repo/security/policy"
	tplSecurityReports    templates.TplName = "repo/security/reports"
	tplSecurityReportNew  templates.TplName = "repo/security/report_new"
	tplSecurityReportView templates.TplName = "repo/security/report_view"
)

var securityReportSeverities = []security_report_model.Severity{
	security_report_model.SeverityLow, security_report_model.SeverityMedium, security_report_model.SeverityHigh, security_report_model.SeverityCritical,
}

func securityReportViewer(ctx *context.Context) security_report_model.Viewer {
	return security_report_model.NewViewer(ctx.Doer, ctx.Repo.Permission)
}

func PrepareSecurityReports(ctx *context.Context) {
	ctx.Data["PageIsSecurityReports"] = true
	ctx.Data["CanReportVulnerability"] = ctx.IsSigned && ctx.Doer.IsIndividual() && !ctx.Repo.Repository.IsArchived
}

func renderSecurityReportMarkdown(ctx *context.Context, footnoteID, content string) (template.HTML, error) {
	rctx := renderhelper.NewRenderContextRepoComment(ctx, ctx.Repo.Repository, renderhelper.RepoCommentOptions{FootnoteContextID: footnoteID})
	return markdown.RenderString(rctx, content)
}

// mentions are left out because the report is private to its participants
func securityReportEditorContext(ctx *context.Context) *templates.MarkdownEditorContext {
	return &templates.MarkdownEditorContext{PreviewMode: "comment", PreviewLink: ctx.Repo.RepoLink + "/markup"}
}

// jsonSecurityReportError translates the errors a reporter can fix or needs to understand
func jsonSecurityReportError(ctx *context.Context, err error) {
	if msg, ok := securityReportErrorMessage(ctx, err); ok {
		ctx.JSONError(msg)
		return
	}
	ctx.JSONErrorAuto(err)
}

func securityReportErrorMessage(ctx *context.Context, err error) (template.HTML, bool) {
	if tooNew, ok := errors.AsType[security_report_service.ErrAccountTooNew](err); ok {
		return ctx.Tr("repo.security_reports.new.account_too_new", tooNew.MinDays), true
	}
	if tooMany, ok := errors.AsType[security_report_service.ErrTooManyOpenReports](err); ok {
		return ctx.Tr("repo.security_reports.new.too_many_open", tooMany.Max), true
	}
	if errors.Is(err, user_model.ErrBlockedUser) {
		return ctx.Tr("repo.action.blocked_user"), true
	}
	return "", false
}

func SecurityPolicy(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("repo.security_reports.policy")
	ctx.Data["PageIsSecurityPolicy"] = true
	policy := ctx.Repo.Repository.MustGetUnit(ctx, unit.TypeSecurityReports).SecurityReportsConfig().Policy
	if policy != "" {
		rendered, err := renderSecurityReportMarkdown(ctx, "policy", policy)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		ctx.Data["RenderedPolicy"] = rendered
	}
	ctx.HTML(http.StatusOK, tplSecurityPolicy)
}

type securityReportTab struct {
	Name  string
	Icon  string
	Count int64
}

func SecurityReports(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("repo.security_reports")
	repo := ctx.Repo.Repository
	viewer := securityReportViewer(ctx)
	opts := security_report_model.FindReportsOptions{
		ListOptions: db.ListOptions{Page: max(ctx.FormInt("page"), 1), PageSize: setting.UI.IssuePagingNum},
		RepoID:      repo.ID,
		Viewer:      viewer,
		Keyword:     ctx.FormTrim("q"),
	}
	if viewer.IsTriager {
		opts.LabelIDs = issue.PrepareFilterIssueLabels(ctx, repo.ID, repo.Owner).SelectedLabelIDs
		if ctx.Written() {
			return
		}
	}

	tabName := ctx.FormString("tab")
	if tabName != "closed" && tabName != "disclosed" {
		tabName = "open"
	}
	tabs := []securityReportTab{{Name: "open", Icon: "octicon-shield"}, {Name: "closed", Icon: "octicon-shield-x"}, {Name: "disclosed", Icon: "octicon-eye"}}
	listOpts := opts
	for i := range tabs {
		tabOpts := opts
		switch tabs[i].Name {
		case "open":
			tabOpts.IsClosed = optional.Some(false)
		case "closed":
			tabOpts.IsClosed = optional.Some(true)
		case "disclosed":
			tabOpts.Disclosed = optional.Some(true)
		}
		count, err := db.Count[security_report_model.Report](ctx, tabOpts)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		tabs[i].Count = count
		if tabs[i].Name == tabName {
			listOpts = tabOpts
		}
	}

	var states []security_report_model.State
	for state := security_report_model.StateNew; state <= security_report_model.StateSpam; state++ {
		if state.IsClosed() == (tabName != "open") {
			states = append(states, state)
		}
	}
	if state := security_report_model.ParseState(ctx.FormString("state")); state != 0 && state.IsClosed() == (tabName != "open") {
		listOpts.State = state
	}

	reports, total, err := db.FindAndCount[security_report_model.Report](ctx, listOpts)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	reporters, err := user_model.GetUsersMapByIDs(ctx, container.FilterSlice(reports, func(r *security_report_model.Report) (int64, bool) { return r.ReporterID, true }))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	for _, report := range reports {
		report.Repo = repo
		report.Reporter = user_model.GetPossibleUserFromMap(report.ReporterID, reporters)
	}

	ctx.Data["Reports"] = reports
	ctx.Data["Tabs"] = tabs
	ctx.Data["Tab"] = tabName
	ctx.Data["States"] = states
	ctx.Data["SelectedState"] = listOpts.State
	ctx.Data["Keyword"] = opts.Keyword
	ctx.Data["IsTriager"] = viewer.IsTriager
	ctx.Data["Page"] = context.NewPagerBuilder(ctx).TotalCount(total).PerPageLimit(opts.PageSize).CurPage(opts.Page).Build()
	ctx.HTML(http.StatusOK, tplSecurityReports)
}

func NewSecurityReport(ctx *context.Context) {
	ctx.Data["Title"] = ctx.Tr("repo.security_reports.new")
	if err := security_report_service.CheckCanReport(ctx, ctx.Doer, ctx.Repo.Repository); err != nil {
		msg, ok := securityReportErrorMessage(ctx, err)
		if !ok {
			ctx.ServerErrorAuto(err)
			return
		}
		ctx.Data["ReportBlockedMessage"] = msg
	}
	ctx.Data["Severities"] = securityReportSeverities
	ctx.Data["MarkdownEditorContext"] = securityReportEditorContext(ctx)
	ctx.HTML(http.StatusOK, tplSecurityReportNew)
}

func NewSecurityReportPost(ctx *context.Context) {
	severity, ok := security_report_model.ParseSeverity(ctx.FormString("severity"))
	if !ok {
		ctx.JSONErrorAuto(util.NewInvalidArgumentErrorf("invalid severity"))
		return
	}
	report, err := security_report_service.CreateReport(ctx, ctx.Doer, ctx.Repo.Repository, security_report_service.CreateOptions{
		Title:    ctx.FormString("title"),
		Content:  ctx.FormString("content"),
		Severity: severity,
	})
	if err != nil {
		jsonSecurityReportError(ctx, err)
		return
	}
	ctx.JSONRedirect(report.Link())
}

// getSecurityReport responds with 404 if the doer cannot see the report
func getSecurityReport(ctx *context.Context) (*security_report_model.Report, security_report_model.Permissions) {
	report, perms, err := securityReportViewer(ctx).GetReport(ctx, ctx.Repo.Repository.ID, ctx.PathParamInt64("index"))
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil, perms
	}
	report.Repo = ctx.Repo.Repository
	return report, perms
}

type securityReportTimelineItem struct {
	*security_report_model.Activity
	HashTag         string
	Icon            string
	RenderedContent template.HTML
	Label           *issues_model.Label
	Guest           *user_model.User
	Original        *securityReportRef
}

// securityReportRef only links to reports the viewer can see, others are shown as metadata
type securityReportRef struct {
	*security_report_model.Report
	Link string
}

type securityReportStateAction struct {
	State   string
	TextKey string
}

func ViewSecurityReport(ctx *context.Context) {
	report, perms := getSecurityReport(ctx)
	if ctx.Written() {
		return
	}
	viewer := securityReportViewer(ctx)
	if err := report.LoadReporter(ctx); err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["Title"] = report.Title
	rendered, err := renderSecurityReportMarkdown(ctx, "report", report.Content)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	ctx.Data["RenderedContent"] = rendered

	timeline, original := prepareSecurityReportTimeline(ctx, viewer, report, perms)
	if ctx.Written() {
		return
	}
	if perms.CanComment {
		guests, err := security_report_model.GetGuests(ctx, report.ID)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		ctx.Data["Guests"] = guests
	}
	if perms.IsTriager {
		labels, err := security_report_model.GetLabels(ctx, report.ID)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return
		}
		labelsData := &issueSidebarLabelsData{}
		labelsData.retrieve(ctx, ctx.Repo.Repository)
		if ctx.Written() {
			return
		}
		labelsData.SetSelectedLabels(labels)
		ctx.Data["LabelsData"] = labelsData
	}

	canAct := ctx.IsSigned && !ctx.Repo.Repository.IsArchived
	if canAct && perms.IsTriager {
		var actions []securityReportStateAction
		var verdicts []string
		for state := security_report_model.StateNew; state <= security_report_model.StateSpam; state++ {
			switch {
			case !report.State.CanTransitionTo(state):
			case state == security_report_model.StateDuplicate:
				// added below only if there is an original to choose
			case state.IsClosed():
				verdicts = append(verdicts, state.String())
			case !report.State.IsClosed():
				actions = append(actions, securityReportStateAction{State: state.String(), TextKey: "repo.security_reports.action." + state.String()})
			case !report.IsDisclosed():
				actions = append(actions, securityReportStateAction{State: state.String(), TextKey: "repo.security_reports.action.reopen_" + state.String()})
			}
		}
		ctx.Data["StateActions"] = actions
		if report.State.CanTransitionTo(security_report_model.StateDuplicate) {
			candidates, err := security_report_model.FindDuplicateCandidates(ctx, report)
			if err != nil {
				ctx.ServerErrorAuto(err)
				return
			}
			if len(candidates) > 0 {
				verdicts = append(verdicts, security_report_model.StateDuplicate.String())
				ctx.Data["DuplicateCandidates"] = candidates
			}
		}
		ctx.Data["Verdicts"] = verdicts
		ctx.Data["Severities"] = securityReportSeverities
	}

	ctx.Data["SecurityReport"] = report
	ctx.Data["Perms"] = perms
	ctx.Data["CanAct"] = canAct
	ctx.Data["CanSelfClose"] = canAct && !perms.IsTriager && perms.IsReporter && report.State.CanSelfClose()
	ctx.Data["Timeline"] = timeline
	ctx.Data["Original"] = original
	ctx.Data["MarkdownEditorContext"] = securityReportEditorContext(ctx)
	ctx.HTML(http.StatusOK, tplSecurityReportView)
}

func prepareSecurityReportTimeline(ctx *context.Context, viewer security_report_model.Viewer, report *security_report_model.Report, perms security_report_model.Permissions) ([]*securityReportTimelineItem, *securityReportRef) {
	activities, err := db.Find[security_report_model.Activity](ctx, security_report_model.FindActivitiesOptions{ReportID: report.ID, IncludeInternal: perms.IsTriager})
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil, nil
	}
	if err := security_report_model.LoadActivityPosters(ctx, activities); err != nil {
		ctx.ServerErrorAuto(err)
		return nil, nil
	}

	var labelIDs, guestIDs []int64
	reportIDs := []int64{report.DuplicateOfID}
	for _, activity := range activities {
		switch activity.Type {
		case security_report_model.ActivityLabelAdded, security_report_model.ActivityLabelRemoved:
			labelIDs = append(labelIDs, activity.RefID)
		case security_report_model.ActivityGuestAdded, security_report_model.ActivityGuestRemoved:
			guestIDs = append(guestIDs, activity.RefID)
		case security_report_model.ActivityStateChanged:
			reportIDs = append(reportIDs, activity.RefID)
		}
	}
	labels, err := issues_model.GetLabelsByIDs(ctx, labelIDs)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil, nil
	}
	guests, err := user_model.GetUsersMapByIDs(ctx, guestIDs)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil, nil
	}
	refs, err := security_report_model.GetReportsByIDs(ctx, reportIDs)
	if err != nil {
		ctx.ServerErrorAuto(err)
		return nil, nil
	}
	refLinks := make(map[int64]*securityReportRef, len(refs))
	for id, ref := range refs {
		ref.Repo = report.Repo
		refPerms, err := viewer.Permissions(ctx, ref)
		if err != nil {
			ctx.ServerErrorAuto(err)
			return nil, nil
		}
		refLinks[id] = &securityReportRef{Report: ref, Link: util.Iif(refPerms.CanView, ref.Link(), "")}
	}

	items := make([]*securityReportTimelineItem, 0, len(activities))
	for _, activity := range activities {
		item := &securityReportTimelineItem{Activity: activity, HashTag: "activity-" + strconv.FormatInt(activity.ID, 10), Icon: "octicon-pencil"}
		switch activity.Type {
		case security_report_model.ActivityComment:
			if item.RenderedContent, err = renderSecurityReportMarkdown(ctx, item.HashTag, activity.Content); err != nil {
				ctx.ServerErrorAuto(err)
				return nil, nil
			}
		case security_report_model.ActivityLabelAdded, security_report_model.ActivityLabelRemoved:
			for _, label := range labels {
				if label.ID == activity.RefID {
					item.Label = label
				}
			}
			if item.Label == nil {
				continue // the label was deleted
			}
			item.Icon = "octicon-tag"
		case security_report_model.ActivityGuestAdded, security_report_model.ActivityGuestRemoved:
			item.Guest = user_model.GetPossibleUserFromMap(activity.RefID, guests)
			item.Icon = "octicon-person"
		case security_report_model.ActivityStateChanged:
			item.Original = refLinks[activity.RefID]
			item.Icon = "octicon-shield"
		case security_report_model.ActivityDisclosed, security_report_model.ActivityUndisclosed:
			item.Icon = "octicon-eye"
		}
		items = append(items, item)
	}
	return items, refLinks[report.DuplicateOfID]
}

func SecurityReportComment(ctx *context.Context) {
	report, perms := getSecurityReport(ctx)
	if ctx.Written() {
		return
	}
	comment, err := security_report_service.CreateComment(ctx, ctx.Doer, report, perms, ctx.FormString("content"), ctx.FormBool("internal"))
	if err != nil {
		jsonSecurityReportError(ctx, err)
		return
	}
	ctx.JSONRedirect(fmt.Sprintf("%s#activity-%d", report.Link(), comment.ID))
}

func SecurityReportState(ctx *context.Context) {
	report, perms := getSecurityReport(ctx)
	if ctx.Written() {
		return
	}
	state := security_report_model.ParseState(ctx.FormString("state"))
	if state == 0 {
		ctx.JSONErrorAuto(util.NewInvalidArgumentErrorf("invalid state"))
		return
	}
	duplicateOf := util.Iif(state == security_report_model.StateDuplicate, ctx.FormInt64("duplicate_of"), 0)
	if err := security_report_service.ChangeState(ctx, ctx.Doer, report, perms, state, duplicateOf); err != nil {
		jsonSecurityReportError(ctx, err)
		return
	}
	ctx.JSONRedirect(report.Link())
}

func SecurityReportEdit(ctx *context.Context) {
	report, perms := getSecurityReport(ctx)
	if ctx.Written() {
		return
	}
	severity, ok := security_report_model.ParseSeverity(ctx.FormString("severity"))
	if !ok {
		ctx.JSONErrorAuto(util.NewInvalidArgumentErrorf("invalid severity"))
		return
	}
	err := security_report_service.UpdateReport(ctx, ctx.Doer, report, perms, security_report_service.UpdateOptions{
		Title:       optional.Some(ctx.FormString("title")),
		Severity:    optional.Some(severity),
		AdvisoryURL: optional.Some(ctx.FormString("advisory_url")),
	})
	if err != nil {
		jsonSecurityReportError(ctx, err)
		return
	}
	ctx.JSONRedirect(report.Link())
}

func SecurityReportLabels(ctx *context.Context) {
	report, perms := getSecurityReport(ctx)
	if ctx.Written() {
		return
	}
	var labelIDs []int64
	if ids := ctx.FormString("id"); ids != "" {
		var err error
		if labelIDs, err = base.StringsToInt64s(strings.Split(ids, ",")); err != nil {
			ctx.JSONErrorAuto(util.NewInvalidArgumentErrorf("invalid label"))
			return
		}
	}
	if err := security_report_service.ReplaceLabels(ctx, ctx.Doer, report, perms, labelIDs); err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	ctx.JSONOK()
}

func SecurityReportAddGuest(ctx *context.Context) {
	report, perms := getSecurityReport(ctx)
	if ctx.Written() {
		return
	}
	guest, err := user_model.GetUserByName(ctx, ctx.FormTrim("guest"))
	if user_model.IsErrUserNotExist(err) {
		ctx.JSONError(ctx.Tr("form.user_not_exist"))
		return
	} else if err != nil {
		ctx.ServerErrorAuto(err)
		return
	}
	if err := security_report_service.AddGuest(ctx, ctx.Doer, report, perms, guest); err != nil {
		jsonSecurityReportError(ctx, err)
		return
	}
	ctx.JSONRedirect(report.Link())
}

func SecurityReportRemoveGuest(ctx *context.Context) {
	report, perms := getSecurityReport(ctx)
	if ctx.Written() {
		return
	}
	guest, err := user_model.GetUserByID(ctx, ctx.FormInt64("id"))
	if err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	if err := security_report_service.RemoveGuest(ctx, ctx.Doer, report, perms, guest); err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	ctx.JSONRedirect(report.Link())
}

func SecurityReportDisclosure(ctx *context.Context) {
	report, perms := getSecurityReport(ctx)
	if ctx.Written() {
		return
	}
	if err := security_report_service.SetDisclosed(ctx, ctx.Doer, report, perms, ctx.FormBool("disclosed")); err != nil {
		ctx.JSONErrorAuto(err)
		return
	}
	ctx.JSONRedirect(report.Link())
}
