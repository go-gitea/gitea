// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"

	audit_model "gitea.dev/models/audit"
	"gitea.dev/models/db"
	repo_model "gitea.dev/models/repo"
	security_report_model "gitea.dev/models/security_report"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSecurityReportsWeb(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()

	triager := loginUser(t, "user2")
	reporter := loginUser(t, "user4")
	guest := loginUser(t, "user5")
	reader := loginUser(t, "user8")
	const reportsURL = "/user2/repo1/security/reports"
	const report1URL = reportsURL + "/1"
	const internalComment = "Internal: the fix needs a new release branch."

	page := func(session *TestSession, url string) string {
		return session.MakeRequest(t, NewRequest(t, "GET", url), http.StatusOK).Body.String()
	}
	post := func(session *TestSession, url string, values map[string]string, status int) string {
		return session.MakeRequest(t, NewRequestWithValues(t, "POST", url, values), status).Body.String()
	}
	saveSettings := func(minAccountAgeDays, policy string) {
		post(triager, "/user2/repo1/settings", map[string]string{
			"action": "advanced", "enable_code": "on", "enable_security_reports": "on",
			"security_reports_policy": policy, "security_reports_min_account_age_days": minAccountAgeDays,
		}, http.StatusOK)
	}
	const policy = "Report bugs in **supported** versions."

	saveSettings("36500", policy)
	assert.Contains(t, page(triager, "/user2/repo1/settings"), "Report bugs in **supported** versions.")
	assert.Contains(t, page(reader, "/user2/repo1/security"), "<strong>supported</strong>")
	assert.Contains(t, page(reporter, reportsURL+"/new"), "must be at least 36500 days old")
	post(reporter, reportsURL+"/new", map[string]string{"title": "XSS", "content": "PoC"}, http.StatusBadRequest)
	saveSettings("0", policy)
	saveSettings("0", policy+" Thanks!")
	_, settingsEvents, err := audit_model.FindEvents(t.Context(), &audit_model.EventSearchOptions{Action: audit_model.SecurityReportSettings})
	require.NoError(t, err)
	assert.EqualValues(t, 2, settingsEvents, "a policy edit does not change who can report")

	resp := post(reporter, reportsURL+"/new", map[string]string{"title": "XSS in the wiki", "content": "Steps to reproduce", "severity": "high"}, http.StatusOK)
	assert.Equal(t, report1URL, *test.ParseJSONRedirect([]byte(resp)).Redirect)
	reader.MakeRequest(t, NewRequest(t, "GET", report1URL), http.StatusNotFound)
	MakeRequest(t, NewRequest(t, "GET", report1URL), http.StatusNotFound)
	assert.NotContains(t, page(reader, reportsURL), "XSS in the wiki")
	assert.Contains(t, page(triager, reportsURL+"?q=wiki"), "XSS in the wiki")

	post(reporter, report1URL+"/comments", map[string]string{"content": "More details"}, http.StatusOK)
	post(reporter, report1URL+"/comments", map[string]string{"content": "sneaky", "internal": "on"}, http.StatusForbidden)
	post(triager, report1URL+"/comments", map[string]string{"content": internalComment, "internal": "on"}, http.StatusOK)
	assert.Contains(t, page(triager, report1URL), internalComment)
	body := page(reporter, report1URL)
	assert.Contains(t, body, "More details")
	assert.NotContains(t, body, internalComment)

	post(reporter, report1URL+"/state", map[string]string{"state": "triaged"}, http.StatusForbidden)
	post(triager, report1URL+"/state", map[string]string{"state": "needs_more_info"}, http.StatusOK)
	post(triager, report1URL+"/state", map[string]string{"state": "triaged"}, http.StatusOK)
	post(triager, report1URL+"/labels", map[string]string{"id": "1"}, http.StatusOK)
	report1 := unittest.AssertExistsAndLoadBean(t, &security_report_model.Report{RepoID: 1, Index: 1})
	unittest.AssertExistsAndLoadBean(t, &security_report_model.LabelLink{ReportID: report1.ID, LabelID: 1})

	post(reader, reportsURL+"/new", map[string]string{"title": "XSS again", "content": "Same bug"}, http.StatusOK)
	post(triager, report1URL+"/state", map[string]string{"state": "duplicate", "duplicate_of": "2"}, http.StatusBadRequest)
	post(triager, reportsURL+"/2/state", map[string]string{"state": "duplicate", "duplicate_of": "1"}, http.StatusOK)
	body = page(reader, reportsURL+"/2")
	assert.Contains(t, body, "#1")
	assert.NotContains(t, body, `href="`+report1URL+`"`, "the original is shown as metadata only")
	assert.NotContains(t, body, `<span class="ui basic label">high</span>`, "the original's severity is hidden too")

	post(triager, report1URL+"/guests", map[string]string{"guest": "user5"}, http.StatusOK)
	assert.Contains(t, page(guest, report1URL), "Steps to reproduce")

	post(triager, report1URL+"/disclosure?disclosed=true", nil, http.StatusBadRequest)
	post(triager, report1URL+"/state", map[string]string{"state": "resolved"}, http.StatusOK)
	post(triager, report1URL+"/disclosure?disclosed=true", nil, http.StatusOK)
	body = page(reader, report1URL)
	assert.Contains(t, body, "More details")
	assert.NotContains(t, body, internalComment)
	assert.Contains(t, page(reader, reportsURL+"?tab=disclosed"), "XSS in the wiki")

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	repo.IsPrivate = true
	_, err = db.GetEngine(t.Context()).ID(repo.ID).Cols("is_private").Update(repo)
	require.NoError(t, err)
	guest.MakeRequest(t, NewRequest(t, "GET", report1URL), http.StatusNotFound)

	post(triager, "/user2/repo1/settings", map[string]string{"action": "advanced", "enable_code": "on"}, http.StatusOK)
	assert.False(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1}).UnitEnabled(t.Context(), unit.TypeSecurityReports))
}
