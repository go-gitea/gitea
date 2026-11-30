// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	gocontext "context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	security_report_model "gitea.dev/models/security_report"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/optional"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/timeutil"
	"gitea.dev/modules/util"
	"gitea.dev/modules/web"
	"gitea.dev/routers/api/v1/utils"
	"gitea.dev/services/context"
	"gitea.dev/services/convert"
	security_report_service "gitea.dev/services/security_report"
)

func securityReportViewer(ctx *context.APIContext) security_report_model.Viewer {
	return security_report_model.NewViewer(ctx.Doer, ctx.Repo.Permission)
}

func securityReportError(ctx *context.APIContext, err error) {
	switch {
	case errors.Is(err, util.ErrNotExist):
		ctx.APIErrorNotFound()
	case errors.Is(err, util.ErrPermissionDenied):
		ctx.APIError(http.StatusForbidden, err.Error())
	case errors.Is(err, util.ErrInvalidArgument):
		ctx.APIError(http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, util.ErrAlreadyExist):
		ctx.APIError(http.StatusConflict, err.Error())
	default:
		ctx.APIErrorInternal(err)
	}
}

// getSecurityReport responds with 404 if the doer cannot see the report
func getSecurityReport(ctx *context.APIContext) (*security_report_model.Report, security_report_model.Permissions) {
	report, perms, err := securityReportViewer(ctx).GetReport(ctx, ctx.Repo.Repository.ID, ctx.PathParamInt64("index"))
	if err != nil {
		securityReportError(ctx, err)
		return nil, perms
	}
	report.Repo = ctx.Repo.Repository
	return report, perms
}

func respondSecurityReport(ctx *context.APIContext, status int, report *security_report_model.Report, perms security_report_model.Permissions) {
	apiReport, err := convert.ToSecurityReport(ctx, report, perms.IsTriager, ctx.Doer)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.JSON(status, apiReport)
}

// ListSecurityReports lists the security reports the doer can see
func ListSecurityReports(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/security/reports repository repoListSecurityReports
	// ---
	// summary: List the security reports of a repository the doer can see
	// description: Triagers see every report, others see their own reports, the reports they are a guest on and disclosed reports. Labels and guests are only returned by the single report endpoint.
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
	// - name: state
	//   in: query
	//   description: "`open`, `closed`, `all` or a single state, the default is `all` with `disclosed=true` and `open` otherwise"
	//   type: string
	// - name: q
	//   in: query
	//   description: search the title, and for triagers also the content
	//   type: string
	// - name: labels
	//   in: query
	//   description: comma separated label names, only for triagers
	//   type: string
	// - name: disclosed
	//   in: query
	//   description: filter by disclosure
	//   type: boolean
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
	//     "$ref": "#/responses/SecurityReportList"
	//   default:
	//     "$ref": "#/responses/error"

	opts := security_report_model.FindReportsOptions{
		ListOptions: utils.GetListOptions(ctx),
		RepoID:      ctx.Repo.Repository.ID,
		Viewer:      securityReportViewer(ctx),
		Disclosed:   ctx.FormOptionalBool("disclosed"),
		Keyword:     strings.TrimSpace(ctx.FormString("q")),
	}
	// disclosed reports are always closed
	switch state := ctx.FormString("state", util.Iif(opts.Disclosed.ValueOrDefault(false), "all", "open")); state {
	case "all":
	case "open", "closed":
		opts.IsClosed = optional.Some(state == "closed")
	default:
		if opts.State = security_report_model.ParseState(state); opts.State == 0 {
			ctx.APIError(http.StatusUnprocessableEntity, "unknown state "+state)
			return
		}
	}
	if names := ctx.FormString("labels"); names != "" && opts.Viewer.IsTriager {
		labels, err := security_report_service.RepoAndOrgLabels(ctx, ctx.Repo.Repository)
		if err != nil {
			ctx.APIErrorInternal(err)
			return
		}
		for name := range strings.SplitSeq(names, ",") {
			idx := slices.IndexFunc(labels, func(label *issues_model.Label) bool { return label.Name == strings.TrimSpace(name) })
			if idx < 0 {
				ctx.SetTotalCountHeader(0)
				ctx.JSON(http.StatusOK, []*api.SecurityReport{})
				return
			}
			opts.LabelIDs = append(opts.LabelIDs, labels[idx].ID)
		}
	}

	reports, total, err := db.FindAndCount[security_report_model.Report](ctx, opts)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	for _, report := range reports {
		report.Repo = ctx.Repo.Repository
	}
	apiReports, err := convert.ToSecurityReportList(ctx, reports, ctx.Doer)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.SetLinkHeader(total, opts.PageSize)
	ctx.SetTotalCountHeader(total)
	ctx.JSON(http.StatusOK, apiReports)
}

// CreateSecurityReport reports a vulnerability
func CreateSecurityReport(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/security/reports repository repoCreateSecurityReport
	// ---
	// summary: Report a vulnerability privately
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
	//     "$ref": "#/definitions/CreateSecurityReportOption"
	// responses:
	//   "201":
	//     "$ref": "#/responses/SecurityReport"
	//   default:
	//     "$ref": "#/responses/error"

	form := web.GetForm[*api.CreateSecurityReportOption](ctx)
	severity, ok := security_report_model.ParseSeverity(string(form.Severity))
	if !ok {
		ctx.APIError(http.StatusUnprocessableEntity, "unknown severity "+string(form.Severity))
		return
	}
	report, err := security_report_service.CreateReport(ctx, ctx.Doer, ctx.Repo.Repository, security_report_service.CreateOptions{
		Title: form.Title, Content: form.Content, Severity: severity,
	})
	if err != nil {
		securityReportError(ctx, err)
		return
	}
	perms, err := securityReportViewer(ctx).Permissions(ctx, report)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	respondSecurityReport(ctx, http.StatusCreated, report, perms)
}

// GetSecurityReport returns a single security report
func GetSecurityReport(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/security/reports/{index} repository repoGetSecurityReport
	// ---
	// summary: Get a security report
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
	//   description: number of the report
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/SecurityReport"
	//   default:
	//     "$ref": "#/responses/error"

	report, perms := getSecurityReport(ctx)
	if report == nil {
		return
	}
	respondSecurityReport(ctx, http.StatusOK, report, perms)
}

// EditSecurityReport triages a security report
func EditSecurityReport(ctx *context.APIContext) {
	// swagger:operation PATCH /repos/{owner}/{repo}/security/reports/{index} repository repoEditSecurityReport
	// ---
	// summary: Triage a security report
	// description: The content never changes. The reporter can only close an untriaged report as `not_applicable`.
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
	//   description: number of the report
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   schema:
	//     "$ref": "#/definitions/EditSecurityReportOption"
	// responses:
	//   "200":
	//     "$ref": "#/responses/SecurityReport"
	//   "409":
	//     "$ref": "#/responses/error"
	//   default:
	//     "$ref": "#/responses/error"

	form := web.GetForm[*api.EditSecurityReportOption](ctx)
	report, perms := getSecurityReport(ctx)
	if report == nil {
		return
	}
	opts := security_report_service.UpdateOptions{
		Title:       optional.FromPtr(form.Title),
		AdvisoryURL: optional.FromPtr(form.AdvisoryURL),
	}
	if form.DuplicateOf != nil {
		opts.DuplicateOf = *form.DuplicateOf
	}
	if form.Severity != nil {
		severity, ok := security_report_model.ParseSeverity(*form.Severity)
		if !ok {
			ctx.APIError(http.StatusUnprocessableEntity, "unknown severity "+*form.Severity)
			return
		}
		opts.Severity = optional.Some(severity)
	}
	if form.State != nil {
		state := security_report_model.ParseState(string(*form.State))
		if state == 0 {
			ctx.APIError(http.StatusUnprocessableEntity, "unknown state "+string(*form.State))
			return
		}
		opts.State = optional.Some(state)
	}
	if err := security_report_service.UpdateReport(ctx, ctx.Doer, report, perms, opts); err != nil {
		securityReportError(ctx, err)
		return
	}
	respondSecurityReport(ctx, http.StatusOK, report, perms)
}

// ListSecurityReportActivities lists the timeline of a security report
func ListSecurityReportActivities(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/security/reports/{index}/activities repository repoListSecurityReportActivities
	// ---
	// summary: List the timeline of a security report
	// description: Internal comments and label changes are only listed for triagers, guest changes only for participants.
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
	//   description: number of the report
	//   type: integer
	//   format: int64
	//   required: true
	// - name: since
	//   in: query
	//   description: if provided, only entries created at or after this time are returned.
	//   type: string
	//   format: date-time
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
	//     "$ref": "#/responses/SecurityReportActivityList"
	//   default:
	//     "$ref": "#/responses/error"

	report, perms := getSecurityReport(ctx)
	if report == nil {
		return
	}
	_, since, err := context.GetQueryBeforeSince(ctx.Base)
	if err != nil {
		ctx.APIError(http.StatusUnprocessableEntity, err.Error())
		return
	}
	opts := security_report_model.FindActivitiesOptions{
		ListOptions: utils.GetListOptions(ctx),
		ReportID:    report.ID,
		Perms:       perms,
		Since:       timeutil.TimeStamp(since),
	}
	activities, total, err := db.FindAndCount[security_report_model.Activity](ctx, opts)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	apiActivities, err := convert.ToSecurityReportActivities(ctx, report, activities, ctx.Doer)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.SetLinkHeader(total, opts.PageSize)
	ctx.SetTotalCountHeader(total)
	ctx.JSON(http.StatusOK, apiActivities)
}

// CreateSecurityReportComment comments on a security report
func CreateSecurityReportComment(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/security/reports/{index}/comments repository repoCreateSecurityReportComment
	// ---
	// summary: Comment on a security report
	// description: Comments cannot be edited or deleted.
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
	//   description: number of the report
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   schema:
	//     "$ref": "#/definitions/CreateSecurityReportCommentOption"
	// responses:
	//   "201":
	//     "$ref": "#/responses/SecurityReportActivity"
	//   default:
	//     "$ref": "#/responses/error"

	form := web.GetForm[*api.CreateSecurityReportCommentOption](ctx)
	report, perms := getSecurityReport(ctx)
	if report == nil {
		return
	}
	comment, err := security_report_service.CreateComment(ctx, ctx.Doer, report, perms, form.Body, form.Internal)
	if err != nil {
		securityReportError(ctx, err)
		return
	}
	apiComments, err := convert.ToSecurityReportActivities(ctx, report, []*security_report_model.Activity{comment}, ctx.Doer)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.JSON(http.StatusCreated, apiComments[0])
}

// ListSecurityReportGuests lists the users invited to a security report
func ListSecurityReportGuests(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/security/reports/{index}/guests repository repoListSecurityReportGuests
	// ---
	// summary: List the guests of a security report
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
	//   description: number of the report
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/UserList"
	//   default:
	//     "$ref": "#/responses/error"

	report, perms := getSecurityReport(ctx)
	if report == nil {
		return
	}
	if !perms.CanComment {
		ctx.APIError(http.StatusForbidden, "only participants can list the guests")
		return
	}
	guests, err := security_report_model.GetGuests(ctx, report.ID)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.JSON(http.StatusOK, convert.ToUsers(ctx, ctx.Doer, guests))
}

func changeSecurityReportGuest(ctx *context.APIContext, change func(gocontext.Context, *user_model.User, *security_report_model.Report, security_report_model.Permissions, *user_model.User) error) {
	report, perms := getSecurityReport(ctx)
	if report == nil {
		return
	}
	guest, err := user_model.GetUserByName(ctx, ctx.PathParam("user"))
	if err != nil {
		securityReportError(ctx, err)
		return
	}
	if err := change(ctx, ctx.Doer, report, perms, guest); err != nil {
		securityReportError(ctx, err)
		return
	}
	ctx.Status(http.StatusNoContent)
}

// AddSecurityReportGuest invites a user to a security report
func AddSecurityReportGuest(ctx *context.APIContext) {
	// swagger:operation PUT /repos/{owner}/{repo}/security/reports/{index}/guests/{user} repository repoAddSecurityReportGuest
	// ---
	// summary: Invite a user to a security report
	// description: The user must be able to read the security reports of the repository.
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
	//   description: number of the report
	//   type: integer
	//   format: int64
	//   required: true
	// - name: user
	//   in: path
	//   description: username of the guest
	//   type: string
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	changeSecurityReportGuest(ctx, security_report_service.AddGuest)
}

// RemoveSecurityReportGuest removes a user from a security report
func RemoveSecurityReportGuest(ctx *context.APIContext) {
	// swagger:operation DELETE /repos/{owner}/{repo}/security/reports/{index}/guests/{user} repository repoRemoveSecurityReportGuest
	// ---
	// summary: Remove a guest from a security report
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
	//   description: number of the report
	//   type: integer
	//   format: int64
	//   required: true
	// - name: user
	//   in: path
	//   description: username of the guest
	//   type: string
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	changeSecurityReportGuest(ctx, security_report_service.RemoveGuest)
}

// getSecurityReportForTriage also returns the labels, which only triagers see
func getSecurityReportForTriage(ctx *context.APIContext) (*security_report_model.Report, security_report_model.Permissions, []*issues_model.Label) {
	report, perms := getSecurityReport(ctx)
	if report == nil {
		return nil, perms, nil
	}
	if !perms.IsTriager {
		ctx.APIError(http.StatusForbidden, "only triagers can see labels")
		return nil, perms, nil
	}
	labels, err := security_report_model.GetLabels(ctx, report.ID)
	if err != nil {
		ctx.APIErrorInternal(err)
		return nil, perms, nil
	}
	return report, perms, labels
}

func labelIDs(labels []*issues_model.Label) []int64 {
	ids := make([]int64, 0, len(labels))
	for _, label := range labels {
		ids = append(ids, label.ID)
	}
	return ids
}

// resolveSecurityReportLabels accepts label IDs or names like the issue label endpoints
func resolveSecurityReportLabels(ctx *context.APIContext, form *api.IssueLabelsOption) ([]*issues_model.Label, bool) {
	available, err := security_report_service.RepoAndOrgLabels(ctx, ctx.Repo.Repository)
	if err != nil {
		ctx.APIErrorInternal(err)
		return nil, false
	}
	labels := make([]*issues_model.Label, 0, len(form.Labels))
	for _, label := range form.Labels {
		var idx int
		switch label := label.(type) {
		case float64:
			idx = slices.IndexFunc(available, func(l *issues_model.Label) bool { return l.ID == int64(label) })
		case string:
			idx = slices.IndexFunc(available, func(l *issues_model.Label) bool { return l.Name == label })
		default:
			ctx.APIError(http.StatusBadRequest, "a label must be an integer or a string")
			return nil, false
		}
		if idx < 0 {
			ctx.APIError(http.StatusUnprocessableEntity, fmt.Sprintf("unknown label %v", label))
			return nil, false
		}
		labels = append(labels, available[idx])
	}
	return labels, true
}

func replaceSecurityReportLabels(ctx *context.APIContext, report *security_report_model.Report, perms security_report_model.Permissions, ids []int64, status int) {
	if err := security_report_service.ReplaceLabels(ctx, ctx.Doer, report, perms, ids); err != nil {
		securityReportError(ctx, err)
		return
	}
	if status == http.StatusNoContent {
		ctx.Status(status)
		return
	}
	labels, err := security_report_model.GetLabels(ctx, report.ID)
	if err != nil {
		ctx.APIErrorInternal(err)
		return
	}
	ctx.JSON(status, convert.ToLabelList(labels, ctx.Repo.Repository, ctx.Repo.Owner))
}

// ListSecurityReportLabels lists the labels of a security report
func ListSecurityReportLabels(ctx *context.APIContext) {
	// swagger:operation GET /repos/{owner}/{repo}/security/reports/{index}/labels repository repoListSecurityReportLabels
	// ---
	// summary: List the labels of a security report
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
	//   description: number of the report
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "200":
	//     "$ref": "#/responses/LabelList"
	//   default:
	//     "$ref": "#/responses/error"

	report, _, labels := getSecurityReportForTriage(ctx)
	if report == nil {
		return
	}
	ctx.JSON(http.StatusOK, convert.ToLabelList(labels, ctx.Repo.Repository, ctx.Repo.Owner))
}

// AddSecurityReportLabels adds labels to a security report
func AddSecurityReportLabels(ctx *context.APIContext) {
	// swagger:operation POST /repos/{owner}/{repo}/security/reports/{index}/labels repository repoAddSecurityReportLabels
	// ---
	// summary: Add labels to a security report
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
	//   description: number of the report
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   schema:
	//     "$ref": "#/definitions/IssueLabelsOption"
	// responses:
	//   "200":
	//     "$ref": "#/responses/LabelList"
	//   default:
	//     "$ref": "#/responses/error"

	form := web.GetForm[*api.IssueLabelsOption](ctx)
	report, perms, labels := getSecurityReportForTriage(ctx)
	if report == nil {
		return
	}
	added, ok := resolveSecurityReportLabels(ctx, form)
	if !ok {
		return
	}
	// like on issues, an added label replaces the current label of its exclusive scope
	labels = issues_model.RemoveDuplicateExclusiveLabels(append(labels, added...))
	replaceSecurityReportLabels(ctx, report, perms, labelIDs(labels), http.StatusOK)
}

// ReplaceSecurityReportLabels replaces the labels of a security report
func ReplaceSecurityReportLabels(ctx *context.APIContext) {
	// swagger:operation PUT /repos/{owner}/{repo}/security/reports/{index}/labels repository repoReplaceSecurityReportLabels
	// ---
	// summary: Replace the labels of a security report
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
	//   description: number of the report
	//   type: integer
	//   format: int64
	//   required: true
	// - name: body
	//   in: body
	//   schema:
	//     "$ref": "#/definitions/IssueLabelsOption"
	// responses:
	//   "200":
	//     "$ref": "#/responses/LabelList"
	//   default:
	//     "$ref": "#/responses/error"

	form := web.GetForm[*api.IssueLabelsOption](ctx)
	report, perms, _ := getSecurityReportForTriage(ctx)
	if report == nil {
		return
	}
	labels, ok := resolveSecurityReportLabels(ctx, form)
	if !ok {
		return
	}
	replaceSecurityReportLabels(ctx, report, perms, labelIDs(labels), http.StatusOK)
}

// ClearSecurityReportLabels removes all labels from a security report
func ClearSecurityReportLabels(ctx *context.APIContext) {
	// swagger:operation DELETE /repos/{owner}/{repo}/security/reports/{index}/labels repository repoClearSecurityReportLabels
	// ---
	// summary: Remove all labels from a security report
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
	//   description: number of the report
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	report, perms, _ := getSecurityReportForTriage(ctx)
	if report == nil {
		return
	}
	replaceSecurityReportLabels(ctx, report, perms, nil, http.StatusNoContent)
}

// RemoveSecurityReportLabel removes a label from a security report
func RemoveSecurityReportLabel(ctx *context.APIContext) {
	// swagger:operation DELETE /repos/{owner}/{repo}/security/reports/{index}/labels/{id} repository repoRemoveSecurityReportLabel
	// ---
	// summary: Remove a label from a security report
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
	//   description: number of the report
	//   type: integer
	//   format: int64
	//   required: true
	// - name: id
	//   in: path
	//   description: id of the label to remove
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   default:
	//     "$ref": "#/responses/error"

	report, perms, labels := getSecurityReportForTriage(ctx)
	if report == nil {
		return
	}
	ids := labelIDs(labels)
	remaining := slices.DeleteFunc(slices.Clone(ids), func(id int64) bool { return id == ctx.PathParamInt64("id") })
	if len(remaining) == len(ids) {
		ctx.APIErrorNotFound()
		return
	}
	replaceSecurityReportLabels(ctx, report, perms, remaining, http.StatusNoContent)
}

func setSecurityReportDisclosed(ctx *context.APIContext, disclosed bool) {
	report, perms := getSecurityReport(ctx)
	if report == nil {
		return
	}
	if err := security_report_service.SetDisclosed(ctx, ctx.Doer, report, perms, disclosed); err != nil {
		securityReportError(ctx, err)
		return
	}
	ctx.Status(http.StatusNoContent)
}

// DiscloseSecurityReport makes a closed security report visible to everyone who can read the unit
func DiscloseSecurityReport(ctx *context.APIContext) {
	// swagger:operation PUT /repos/{owner}/{repo}/security/reports/{index}/disclosure repository repoDiscloseSecurityReport
	// ---
	// summary: Disclose a closed security report
	// description: Everyone who can read the security reports of the repository then sees the report and its timeline without internal comments.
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
	//   description: number of the report
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   "409":
	//     "$ref": "#/responses/error"
	//   default:
	//     "$ref": "#/responses/error"

	setSecurityReportDisclosed(ctx, true)
}

// UndiscloseSecurityReport makes a disclosed security report private again
func UndiscloseSecurityReport(ctx *context.APIContext) {
	// swagger:operation DELETE /repos/{owner}/{repo}/security/reports/{index}/disclosure repository repoUndiscloseSecurityReport
	// ---
	// summary: Make a disclosed security report private again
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
	//   description: number of the report
	//   type: integer
	//   format: int64
	//   required: true
	// responses:
	//   "204":
	//     "$ref": "#/responses/empty"
	//   "409":
	//     "$ref": "#/responses/error"
	//   default:
	//     "$ref": "#/responses/error"

	setSecurityReportDisclosed(ctx, false)
}
