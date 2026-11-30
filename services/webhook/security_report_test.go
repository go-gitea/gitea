// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package webhook

import (
	"testing"

	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	security_report_model "gitea.dev/models/security_report"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	webhook_model "gitea.dev/models/webhook"
	"gitea.dev/modules/json"
	api "gitea.dev/modules/structs"
	webhook_module "gitea.dev/modules/webhook"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testWebhookSecurityReport(t *testing.T) {
	ctx := t.Context()
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	triager := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	reporter := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 5})
	require.NoError(t, db.Insert(ctx, &repo_model.RepoUnit{RepoID: repo.ID, Type: unit.TypeSecurityReports, Config: &repo_model.SecurityReportsConfig{}}))
	hook := &webhook_model.Webhook{RepoID: repo.ID, Type: webhook_module.GITEA, Events: `{"send_everything":true}`, IsActive: true}
	require.NoError(t, db.Insert(ctx, hook))

	report := &security_report_model.Report{RepoID: repo.ID, ReporterID: reporter.ID, Title: "XSS in the renderer", Content: "PoC"}
	require.NoError(t, security_report_model.CreateReport(ctx, report))
	comment := func(isInternal bool) *security_report_model.Activity {
		return &security_report_model.Activity{ID: 7, ReportID: report.ID, PosterID: triager.ID, Type: security_report_model.ActivityComment, IsInternal: isInternal, Content: "confirmed"}
	}

	notifier := new(webhookNotifier)
	notifier.NewSecurityReport(ctx, reporter, report)
	notifier.SecurityReportCommented(ctx, triager, report, comment(true))
	notifier.SecurityReportCommented(ctx, triager, report, comment(false))

	tasks, err := hook.History(ctx, 1)
	require.NoError(t, err)
	require.Len(t, tasks, 2, "internal comments never fire")
	for _, task := range tasks {
		assert.Equal(t, webhook_module.HookEventSecurityReport, task.EventType)
		for _, secret := range []string{report.Title, report.Content, "confirmed"} {
			assert.NotContains(t, task.PayloadContent, secret)
		}
		_, err := newPayload(discordConvertor{}, []byte(task.PayloadContent), task.EventType)
		assert.NoError(t, err)
	}

	var commented, created api.SecurityReportPayload
	require.NoError(t, json.Unmarshal([]byte(tasks[0].PayloadContent), &commented))
	require.NoError(t, json.Unmarshal([]byte(tasks[1].PayloadContent), &created))
	assert.Equal(t, api.HookSecurityReportCreated, created.Action)
	assert.Nil(t, created.Sender, "the reporter stays anonymous")
	assert.Equal(t, report.UUID, created.Report.UUID)
	assert.Equal(t, api.HookSecurityReportCommented, commented.Action)
	assert.EqualValues(t, 7, commented.ActivityID)
	require.NotNil(t, commented.Sender)
	assert.Equal(t, triager.ID, commented.Sender.ID)
}
