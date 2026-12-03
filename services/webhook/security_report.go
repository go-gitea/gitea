// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package webhook

import (
	"context"
	"fmt"

	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	security_report_model "gitea.dev/models/security_report"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/log"
	api "gitea.dev/modules/structs"
	webhook_module "gitea.dev/modules/webhook"
	"gitea.dev/services/convert"
)

func (*webhookNotifier) NewSecurityReport(ctx context.Context, doer *user_model.User, report *security_report_model.Report) {
	notifySecurityReport(ctx, doer, report, &api.SecurityReportPayload{Action: api.HookSecurityReportCreated})
}

func (*webhookNotifier) SecurityReportStateChanged(ctx context.Context, doer *user_model.User, report *security_report_model.Report, oldState security_report_model.State) {
	notifySecurityReport(ctx, doer, report, &api.SecurityReportPayload{Action: api.HookSecurityReportStateChanged, FromState: oldState.String()})
}

func (*webhookNotifier) SecurityReportCommented(ctx context.Context, doer *user_model.User, report *security_report_model.Report, comment *security_report_model.Activity) {
	if comment.IsInternal {
		return
	}
	notifySecurityReport(ctx, doer, report, &api.SecurityReportPayload{Action: api.HookSecurityReportCommented, ActivityID: comment.ID})
}

func (*webhookNotifier) SecurityReportDisclosed(ctx context.Context, doer *user_model.User, report *security_report_model.Report) {
	notifySecurityReport(ctx, doer, report, &api.SecurityReportPayload{Action: api.HookSecurityReportDisclosed})
}

func (*webhookNotifier) SecurityReportUndisclosed(ctx context.Context, doer *user_model.User, report *security_report_model.Report) {
	notifySecurityReport(ctx, doer, report, &api.SecurityReportPayload{Action: api.HookSecurityReportUndisclosed})
}

// notifySecurityReport sends a notice without title, content or comment text, the receiver fetches details through the API
func notifySecurityReport(ctx context.Context, doer *user_model.User, report *security_report_model.Report, payload *api.SecurityReportPayload) {
	if err := report.LoadRepo(ctx); err != nil {
		log.Error("LoadRepo: %v", err)
		return
	}
	perms, err := security_report_model.UserPermissions(ctx, doer, report)
	if err != nil {
		log.Error("UserPermissions: %v", err)
		return
	}
	if perms.IsTriager && !perms.IsReporter {
		payload.Sender = convert.ToUser(ctx, doer, nil)
	}
	link := fmt.Sprintf("/security/reports/%d", report.Index)
	payload.Report = &api.SecurityReportRef{
		UUID:     report.UUID,
		Number:   report.Index,
		State:    report.State.String(),
		Severity: report.Severity.String(),
		HTMLURL:  report.Repo.HTMLURL(ctx) + link,
		URL:      report.Repo.APIURL(ctx) + link,
	}
	payload.Repository = convert.ToRepo(ctx, report.Repo, access_model.Permission{AccessMode: perm.AccessModeOwner})
	if err := PrepareWebhooks(ctx, EventSource{Repository: report.Repo}, webhook_module.HookEventSecurityReport, payload); err != nil {
		log.Error("PrepareWebhooks [security_report %d]: %v", report.ID, err)
	}
}
