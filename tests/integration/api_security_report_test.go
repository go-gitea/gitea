// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	actions_model "gitea.dev/models/actions"
	audit_model "gitea.dev/models/audit"
	auth_model "gitea.dev/models/auth"
	"gitea.dev/models/db"
	issues_model "gitea.dev/models/issues"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unit"
	"gitea.dev/models/unittest"
	user_model "gitea.dev/models/user"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/modules/timeutil"
	repo_service "gitea.dev/services/repository"
	security_report_service "gitea.dev/services/security_report"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func securityReportRequest(t *testing.T, method, url, token string, body any, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := NewRequestWithJSON(t, method, url, body)
	if body == nil {
		req = NewRequest(t, method, url)
	}
	return MakeRequest(t, req.AddTokenAuth(token), status)
}

func TestAPISecurityReports(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	defer test.MockVariableValue(&setting.Audit.RecordOutput, setting.AuditRecordOutputDatabase)()

	const base = "/api/v1/repos/user2/repo1/security/reports"
	triagerSession := loginUser(t, "user2")
	triager := getTokenForLoggedInUser(t, triagerSession, auth_model.AccessTokenScopeWriteRepository)
	publicOnly := getTokenForLoggedInUser(t, triagerSession, auth_model.AccessTokenScopeWriteRepository, auth_model.AccessTokenScopePublicOnly)
	reporter := getUserToken(t, "user4", auth_model.AccessTokenScopeWriteRepository)
	reader := getUserToken(t, "user5", auth_model.AccessTokenScopeWriteRepository)

	securityReportRequest(t, "GET", base, triager, nil, http.StatusNotFound)
	repo := DecodeJSON(t, securityReportRequest(t, "PATCH", "/api/v1/repos/user2/repo1", triager, &api.EditRepoOption{HasSecurityReports: new(true)}, http.StatusOK), &api.Repository{})
	assert.True(t, repo.HasSecurityReports)
	events, _, err := audit_model.FindEvents(t.Context(), &audit_model.EventSearchOptions{Action: audit_model.SecurityReportSettings})
	require.NoError(t, err)
	assert.Len(t, events, 1)

	create := func(token, title string) *api.SecurityReport {
		resp := securityReportRequest(t, "POST", base, token, &api.CreateSecurityReportOption{Title: title, Content: "PoC"}, http.StatusCreated)
		return DecodeJSON(t, resp, &api.SecurityReport{})
	}
	activities := func(token string, number int64) (types []string) {
		resp := securityReportRequest(t, "GET", fmt.Sprintf("%s/%d/activities", base, number), token, nil, http.StatusOK)
		for _, activity := range DecodeJSON(t, resp, []*api.SecurityReportActivity{}) {
			types = append(types, string(activity.Type)+":"+activity.Body+activity.NewValue)
		}
		return types
	}

	t.Run("Lifecycle", func(t *testing.T) {
		report := create(reporter, "XSS")
		assert.Equal(t, api.SecurityReportStateNew, report.State)
		url := fmt.Sprintf("%s/%d", base, report.Number)

		securityReportRequest(t, "GET", url, reader, nil, http.StatusNotFound)
		securityReportRequest(t, "GET", url, publicOnly, nil, http.StatusNotFound)
		assert.Empty(t, DecodeJSON(t, securityReportRequest(t, "GET", base, reader, nil, http.StatusOK), []*api.SecurityReport{}))

		securityReportRequest(t, "POST", url+"/comments", reporter, &api.CreateSecurityReportCommentOption{Body: "more details"}, http.StatusCreated)
		securityReportRequest(t, "POST", url+"/comments", reporter, &api.CreateSecurityReportCommentOption{Body: "x", Internal: true}, http.StatusForbidden)
		securityReportRequest(t, "POST", url+"/comments", triager, &api.CreateSecurityReportCommentOption{Body: "secret", Internal: true}, http.StatusCreated)
		securityReportRequest(t, "PATCH", url, reporter, map[string]any{"title": "changed"}, http.StatusForbidden)
		securityReportRequest(t, "PATCH", url, triager, map[string]any{"state": "needs_more_info"}, http.StatusOK)
		securityReportRequest(t, "PATCH", url, triager, map[string]any{"state": "triaged", "severity": "high"}, http.StatusOK)
		securityReportRequest(t, "PUT", url+"/disclosure", triager, nil, http.StatusUnprocessableEntity)
		resolved := DecodeJSON(t, securityReportRequest(t, "PATCH", url, triager, map[string]any{"state": "resolved", "advisory_url": "https://example.com/advisory"}, http.StatusOK), &api.SecurityReport{})
		assert.Equal(t, api.SecurityReportStateResolved, resolved.State)
		assert.NotNil(t, resolved.Closed)
		assert.Equal(t, "PoC", resolved.Content)

		public := []string{"comment:more details", "state_changed:needs_more_info", "severity_changed:high", "state_changed:triaged", "advisory_url_changed:https://example.com/advisory", "state_changed:resolved"}
		assert.Equal(t, public, activities(reporter, report.Number))
		assert.Contains(t, activities(triager, report.Number), "comment:secret")

		securityReportRequest(t, "PUT", url+"/guests/user8", triager, nil, http.StatusNoContent)
		guests := DecodeJSON(t, securityReportRequest(t, "GET", url+"/guests", reporter, nil, http.StatusOK), []*api.User{})
		require.Len(t, guests, 1)
		assert.Equal(t, "user8", guests[0].UserName)

		labelNames := func(resp *httptest.ResponseRecorder) (names []string) {
			for _, label := range DecodeJSON(t, resp, []*api.Label{}) {
				names = append(names, label.Name)
			}
			return names
		}
		for _, name := range []string{"priority/low", "priority/high"} {
			require.NoError(t, issues_model.NewLabel(t.Context(), &issues_model.Label{RepoID: 1, Name: name, Color: "#ff0000", Exclusive: true}))
		}
		securityReportRequest(t, "POST", url+"/labels", triager, &api.IssueLabelsOption{Labels: []any{"label1", "priority/low"}}, http.StatusOK)
		resp := securityReportRequest(t, "POST", url+"/labels", triager, &api.IssueLabelsOption{Labels: []any{"priority/high"}}, http.StatusOK)
		assert.Equal(t, []string{"label1", "priority/high"}, labelNames(resp), "an added label replaces the label of its exclusive scope")
		securityReportRequest(t, "DELETE", url+"/labels/1", triager, nil, http.StatusNoContent)
		securityReportRequest(t, "DELETE", url+"/labels/1", triager, nil, http.StatusNotFound)
		securityReportRequest(t, "GET", url+"/labels", reporter, nil, http.StatusForbidden)

		securityReportRequest(t, "PUT", url+"/disclosure", reader, nil, http.StatusNotFound)
		securityReportRequest(t, "PUT", url+"/disclosure", reporter, nil, http.StatusForbidden)
		securityReportRequest(t, "PUT", url+"/disclosure", triager, nil, http.StatusNoContent)
		securityReportRequest(t, "GET", url, reader, nil, http.StatusOK)
		assert.Equal(t, append(public, "disclosed:"), activities(reader, report.Number), "readers see neither labels nor guests")
		securityReportRequest(t, "GET", url+"/guests", reader, nil, http.StatusForbidden)
		securityReportRequest(t, "POST", url+"/comments", reader, &api.CreateSecurityReportCommentOption{Body: "me too"}, http.StatusForbidden)
		assert.Len(t, DecodeJSON(t, securityReportRequest(t, "GET", base+"?disclosed=true", reader, nil, http.StatusOK), []*api.SecurityReport{}), 1)

		securityReportRequest(t, "DELETE", url+"/disclosure", triager, nil, http.StatusNoContent)
		securityReportRequest(t, "GET", url, reader, nil, http.StatusNotFound)
		securityReportRequest(t, "PATCH", url, triager, map[string]any{"state": "triaged"}, http.StatusOK)
		securityReportRequest(t, "PATCH", url, triager, map[string]any{"state": "resolved"}, http.StatusOK)
		securityReportRequest(t, "PUT", url+"/disclosure", triager, nil, http.StatusNoContent)
	})

	t.Run("Duplicates", func(t *testing.T) {
		original := create(reader, "SSRF")
		duplicate := create(reporter, "SSRF again")
		duplicateURL := fmt.Sprintf("%s/%d", base, duplicate.Number)

		securityReportRequest(t, "PATCH", fmt.Sprintf("%s/%d", base, original.Number), triager, map[string]any{"state": "duplicate", "duplicate_of": duplicate.Number}, http.StatusUnprocessableEntity)
		securityReportRequest(t, "PATCH", duplicateURL, triager, map[string]any{"state": "duplicate", "duplicate_of": 999}, http.StatusUnprocessableEntity)
		securityReportRequest(t, "PATCH", duplicateURL, triager, map[string]any{"state": "duplicate", "duplicate_of": original.Number}, http.StatusOK)

		seen := DecodeJSON(t, securityReportRequest(t, "GET", duplicateURL, reporter, nil, http.StatusOK), &api.SecurityReport{})
		require.NotNil(t, seen.DuplicateOf)
		assert.Equal(t, original.Number, seen.DuplicateOf.Number)
		assert.Equal(t, api.SecurityReportStateNew, seen.DuplicateOf.State)
		securityReportRequest(t, "GET", fmt.Sprintf("%s/%d", base, original.Number), reporter, nil, http.StatusNotFound)

		visible := DecodeJSON(t, securityReportRequest(t, "GET", base+"?state=all", publicOnly, nil, http.StatusOK), []*api.SecurityReport{})
		require.Len(t, visible, 1, "a public-only token of a triager only sees disclosed reports")
		assert.NotNil(t, visible[0].Disclosed)
	})

	t.Run("Gating", func(t *testing.T) {
		ru := unittest.AssertExistsAndLoadBean(t, &repo_model.RepoUnit{RepoID: 1, Type: unit.TypeSecurityReports})
		ru.Config = &repo_model.SecurityReportsConfig{MinAccountAgeDays: 7}
		require.NoError(t, repo_model.UpdateRepoUnitConfig(t.Context(), ru))
		_, err := db.GetEngine(t.Context()).ID(5).Cols("created_unix").NoAutoTime().Update(&user_model.User{CreatedUnix: timeutil.TimeStampNow()})
		require.NoError(t, err)
		securityReportRequest(t, "POST", base, reader, &api.CreateSecurityReportOption{Title: "XSS", Content: "PoC"}, http.StatusForbidden)
	})

	t.Run("ActionsToken", func(t *testing.T) {
		repo4 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 4})
		require.NoError(t, repo_service.UpdateRepositoryUnits(t.Context(), repo4, []repo_model.RepoUnit{{RepoID: repo4.ID, Type: unit.TypeSecurityReports}}, nil))
		user2 := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
		_, err := security_report_service.CreateReport(t.Context(), user2, repo4, security_report_service.CreateOptions{Title: "XSS", Content: "PoC"})
		require.NoError(t, err)

		task := unittest.AssertExistsAndLoadBean(t, &actions_model.ActionTask{ID: 47})
		task.GenerateAndFillToken()
		require.NoError(t, actions_model.UpdateTask(t.Context(), task, "token_hash", "token_salt", "token_last_eight"))
		securityReportRequest(t, "GET", "/api/v1/repos/user5/repo4/security/reports/1", task.Token, nil, http.StatusNotFound)
	})
}
