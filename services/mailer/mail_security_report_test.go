// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package mailer

import (
	"testing"

	"gitea.dev/models/db"
	"gitea.dev/models/perm"
	access_model "gitea.dev/models/perm/access"
	repo_model "gitea.dev/models/repo"
	security_report_model "gitea.dev/models/security_report"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	sender_service "gitea.dev/services/mailer/sender"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMailSecurityReport(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	ctx := t.Context()
	defer test.MockVariableValue(&setting.MailService, &setting.Mailer{From: "Gitea", FromEmail: "noreply@example.com"})()
	defer mockMailTemplates(string(tplSecurityReport), "{{.Subject}}", "<p>{{.DoerName}} {{.Title}} {{.Link}}</p>")()
	var sent []*sender_service.Message
	defer test.MockVariableValue(&SendAsync, func(msgs ...*sender_service.Message) { sent = append(sent, msgs...) })()

	user := func(id int64) *user_model.User { return unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: id}) }
	owner, reporter, guest, triager := user(2), user(5), user(8), user(10)
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	require.NoError(t, db.Insert(ctx, &repo_model.RepoUnit{RepoID: repo.ID, Type: unit.TypeSecurityReports, Config: &repo_model.SecurityReportsConfig{}}))
	require.NoError(t, db.Insert(ctx, &repo_model.Collaboration{RepoID: repo.ID, UserID: triager.ID, Mode: perm.AccessModeWrite}))
	require.NoError(t, repo.LoadOwner(ctx))
	require.NoError(t, access_model.RecalculateAccesses(ctx, repo))

	report := &security_report_model.Report{RepoID: repo.ID, ReporterID: reporter.ID, Title: "XSS in the markdown renderer", Content: "PoC"}
	require.NoError(t, security_report_model.CreateReport(ctx, report))
	_, err := security_report_model.AddGuest(ctx, &security_report_model.Guest{ReportID: report.ID, UserID: guest.ID, DoerID: owner.ID})
	require.NoError(t, err)

	popMail := func(recipients ...*user_model.User) []*sender_service.Message {
		t.Helper()
		var want, got []string
		for _, u := range recipients {
			want = append(want, u.EmailTo())
		}
		for _, msg := range sent {
			got = append(got, msg.To)
			for _, secret := range []string{report.Title, report.Content, "confirmed"} {
				assert.NotContains(t, msg.Subject+msg.Body, secret)
			}
		}
		assert.ElementsMatch(t, want, got)
		messages := sent
		sent = nil
		return messages
	}
	comment := func(poster *user_model.User, isInternal bool) *security_report_model.Activity {
		activity := &security_report_model.Activity{ReportID: report.ID, PosterID: poster.ID, Type: security_report_model.ActivityComment, IsInternal: isInternal, Content: "confirmed"}
		require.NoError(t, security_report_model.InsertActivity(ctx, activity))
		return activity
	}

	MailNewSecurityReport(ctx, reporter, report)
	rootID := popMail(owner, triager)[0].Headers["Message-ID"]

	MailSecurityReportCommented(ctx, owner, report, comment(owner, false))
	reply := popMail(reporter, guest)[0]
	assert.NotEqual(t, rootID, reply.Headers["Message-ID"])
	assert.Equal(t, rootID, reply.Headers["In-Reply-To"])

	MailSecurityReportCommented(ctx, triager, report, comment(triager, true))
	popMail(owner)

	MailSecurityReportStateChanged(ctx, owner, report)
	popMail(reporter, guest, triager)

	_, err = db.GetEngine(ctx).ID(repo.ID).Cols("is_private").Update(&repo_model.Repository{IsPrivate: true})
	require.NoError(t, err)
	report.Repo = nil
	MailSecurityReportStateChanged(ctx, owner, report)
	popMail(triager)
}
