// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	auth_model "gitea.dev/models/auth"
	pull_model "gitea.dev/models/pull"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/setting"
	api "gitea.dev/modules/structs"
	"gitea.dev/modules/test"
	"gitea.dev/tests"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIPullArtifacts(t *testing.T) {
	defer tests.PrepareTestEnv(t)()

	const (
		link    = "/api/v1/repos/user2/repo1/pulls/3/artifacts"
		headSHA = "985f0301dba5e7b34be866819cd15ad3d8f508ee" // head of pull request 3
		oldSHA  = "5c050d3b6d2db231ab1f64e324f1b6b9a0b181c2"
	)
	session := loginUser(t, "user2")
	token := getTokenForLoggedInUser(t, session, auth_model.AccessTokenScopeWriteRepository)
	put := func(name string, opts map[string]any, status int) *api.PullArtifact {
		resp := MakeRequest(t, NewRequestWithJSON(t, "PUT", link+"/"+name, opts).AddTokenAuth(token), status)
		if status >= 300 {
			return nil
		}
		return DecodeJSON(t, resp, &api.PullArtifact{})
	}

	report := put("report", map[string]any{"body": "v1", "commit_oid": headSHA}, http.StatusCreated)
	assert.EqualValues(t, 1, report.Number)
	assert.Equal(t, api.PullArtifactTypeGeneric, report.Type)
	assert.Equal(t, "user2", report.Creator.UserName)
	upper := put("report", map[string]any{"body": "v2", "commit_oid": strings.ToUpper(headSHA)}, http.StatusOK)
	assert.Equal(t, headSHA, *upper.CommitOID, "commit IDs are stored lowercase to match head")
	put("report", map[string]any{"type": "embedded_html", "body": "<p>"}, http.StatusConflict)
	put("7", map[string]any{"body": "x"}, http.StatusUnprocessableEntity)
	put("report", map[string]any{"body": "x", "commit_oid": "0000000000000000000000000000000000000000"}, http.StatusUnprocessableEntity)
	put("stale", map[string]any{"body": "old", "commit_oid": oldSHA}, http.StatusCreated)

	resp := MakeRequest(t, NewRequestWithJSON(t, "PATCH", link+"/report", map[string]any{"body": "v3"}).AddTokenAuth(token), http.StatusOK)
	patched := DecodeJSON(t, resp, &api.PullArtifact{})
	assert.Equal(t, "v3", patched.Body)
	assert.Equal(t, headSHA, *patched.CommitOID, "PATCH keeps the commit")

	resp = MakeRequest(t, NewRequest(t, "GET", link).AddTokenAuth(token), http.StatusOK)
	list := DecodeJSON(t, resp, []*api.PullArtifact{})
	require.Len(t, list, 1, "the artifact made for an older commit is left out")
	assert.Equal(t, "report", list[0].Name)
	resp = MakeRequest(t, NewRequest(t, "GET", link+"?commit_oid=all").AddTokenAuth(token), http.StatusOK)
	assert.Len(t, DecodeJSON(t, resp, []*api.PullArtifact{}), 2)

	resp = MakeRequest(t, NewRequest(t, "GET", link+"/1").AddTokenAuth(token), http.StatusOK)
	withVersions := DecodeJSON(t, resp, &api.PullArtifactWithVersions{})
	require.Len(t, withVersions.Versions, 3)
	assert.EqualValues(t, 3, withVersions.Versions[0].Version)
	MakeRequest(t, NewRequest(t, "GET", link+"/report").AddTokenAuth(token), http.StatusNotFound)

	uploadFile := func(t *testing.T, artifact string) *api.Attachment {
		body := &bytes.Buffer{}
		writer := multipart.NewWriter(body)
		part, err := writer.CreateFormFile("attachment", "before.png")
		require.NoError(t, err)
		_, err = part.Write(testGeneratePngBytes())
		require.NoError(t, err)
		require.NoError(t, writer.Close())
		req := NewRequestWithBody(t, "POST", link+"/"+artifact+"/assets", body).AddTokenAuth(token)
		req.Header.Add("Content-Type", writer.FormDataContentType())
		return DecodeJSON(t, MakeRequest(t, req, http.StatusCreated), &api.Attachment{})
	}

	t.Run("Files", func(t *testing.T) {
		attach := uploadFile(t, "report")
		unittest.AssertExistsAndLoadBean(t, &repo_model.Attachment{ID: attach.ID, PullArtifactID: report.ID})

		// the rendered Markdown resolves relative links to the artifact's files
		session.MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/pulls/3/artifacts/1/files/before.png"), http.StatusOK)
		MakeRequest(t, NewRequest(t, "GET", "/user2/repo1/pulls/3/artifacts/1/files/missing.png"), http.StatusNotFound)
	})

	t.Run("HTMLPreview", func(t *testing.T) {
		page := put("page", map[string]any{"type": "embedded_html", "body": "<html><body><script>document.title = 'ok'</script></body></html>"}, http.StatusCreated)
		resp := session.MakeRequest(t, NewRequestf(t, "GET", "/user2/repo1/pulls/3/artifacts/%d", page.Number), http.StatusOK)
		src, ok := NewHTMLParser(t, resp.Body).Find("iframe.external-render-iframe").Attr("data-src")
		require.True(t, ok)

		resp = MakeRequest(t, NewRequest(t, "GET", src), http.StatusOK) // no session, like the sandboxed frame
		csp := resp.Header().Get("Content-Security-Policy")
		assert.Contains(t, csp, "sandbox allow-scripts")
		assert.Contains(t, csp, "default-src 'none'")
		assert.NotContains(t, csp, "connect-src")
		assert.Contains(t, resp.Body.String(), "external-render-helper")
		assert.Contains(t, resp.Body.String(), "document.title = 'ok'")

		uploadFile(t, "page")
		MakeRequest(t, NewRequest(t, "GET", strings.Replace(src, "index.html", "before.png", 1)), http.StatusOK) // relative links in the page reach its files
		MakeRequest(t, NewRequest(t, "GET", strings.Replace(src, "/-/pull-artifacts/", "/-/pull-artifacts/1", 1)), http.StatusNotFound)
	})

	t.Run("Permissions", func(t *testing.T) {
		readerToken := getUserToken(t, "user4", auth_model.AccessTokenScopeWriteRepository)
		MakeRequest(t, NewRequestWithJSON(t, "PUT", link+"/mine", map[string]any{"body": "x"}).AddTokenAuth(readerToken), http.StatusForbidden)
		MakeRequest(t, NewRequest(t, "DELETE", link+"/1").AddTokenAuth(readerToken), http.StatusForbidden)
		MakeRequest(t, NewRequest(t, "GET", "/api/v1/repos/user2/repo1/pulls/1/artifacts").AddTokenAuth(token), http.StatusNotFound) // an issue, not a pull request

		defer test.MockVariableValue(&setting.Repository.PullRequest.EnableArtifacts, false)()
		MakeRequest(t, NewRequest(t, "GET", link).AddTokenAuth(token), http.StatusNotFound)
	})

	MakeRequest(t, NewRequest(t, "DELETE", link+"/1").AddTokenAuth(token), http.StatusNoContent)
	unittest.AssertNotExistsBean(t, &pull_model.Artifact{ID: report.ID})
	unittest.AssertNotExistsBean(t, &repo_model.Attachment{PullArtifactID: report.ID})
	MakeRequest(t, NewRequest(t, "DELETE", link+"/1").AddTokenAuth(token), http.StatusNotFound)
}
