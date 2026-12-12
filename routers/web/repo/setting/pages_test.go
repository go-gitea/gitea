// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package setting

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	actions_model "gitea.dev/models/actions"
	"gitea.dev/models/db"
	pages_model "gitea.dev/models/pages"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/models/unittest"
	"gitea.dev/modules/json"
	pages_content "gitea.dev/modules/pages"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"
	"gitea.dev/services/contexttest"
	pages_service "gitea.dev/services/pages"

	"github.com/stretchr/testify/require"
)

func TestPagesUploadFormLimit(t *testing.T) {
	defer test.MockVariableValue(&setting.Pages.MaxTarGzSize, int64(16))()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	file, err := writer.CreateFormFile("file", "pages.tar.gz")
	require.NoError(t, err)
	_, err = file.Write(make([]byte, setting.Pages.MaxTarGzSize+pagesUploadFormOverhead+1))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	handler := PagesUploadFormLimit(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("oversized upload reached the handler")
	}))
	for _, length := range []int64{int64(body.Len()), -1} {
		request := httptest.NewRequest(http.MethodPost, "/user2/repo1/settings/pages/versions/upload", bytes.NewReader(body.Bytes()))
		request.Header.Set("Content-Type", writer.FormDataContentType())
		request.ContentLength = length
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		require.Equal(t, http.StatusRequestEntityTooLarge, response.Code, "content length %d", length)
	}
}

func postPagesVersion(t *testing.T, data url.Values) {
	t.Helper()
	ctx, _ := contexttest.MockContext(t, "POST /user2/repo1/settings/pages/versions")
	contexttest.LoadUser(t, ctx, 2)
	contexttest.LoadRepo(t, ctx, 1)
	contexttest.MockRequestPostForm(ctx.Req, data)
	PagesVersionsPost(ctx)
	require.Equal(t, http.StatusSeeOther, ctx.Resp.WrittenStatus())
}

func TestPagesUploadArchiveStagesAndCommits(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "index.html"), []byte("Pages upload"), 0o600))
	var archive bytes.Buffer
	require.NoError(t, pages_content.PackDirectory(t.Context(), root, &archive, pages_content.DefaultLimits()))

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", "site.tar.gz")
	require.NoError(t, err)
	_, err = io.Copy(file, &archive)
	require.NoError(t, err)
	require.NoError(t, form.Close())

	stageCtx, stageResp := contexttest.MockContext(t, "POST /user2/repo1/settings/pages/versions/upload")
	request := httptest.NewRequest(http.MethodPost, "/user2/repo1/settings/pages/versions/upload", &body).WithContext(stageCtx.Req.Context())
	request.Header.Set("Content-Type", form.FormDataContentType())
	stageCtx.Req = request
	PagesUploadArchive(stageCtx)
	require.Equal(t, http.StatusOK, stageResp.Code)
	var staged struct {
		UUID string `json:"uuid"`
	}
	require.NoError(t, json.Unmarshal(stageResp.Body.Bytes(), &staged))
	require.NotEmpty(t, staged.UUID)

	postPagesVersion(t, url.Values{"action": {"upload"}, "files": {staged.UUID}})
	site, has, err := pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.True(t, has)
	require.Equal(t, pages_model.PublishSourceArtifact, site.SourceType)
	require.False(t, site.Enabled)
	require.NotZero(t, site.CurrentVersionID)
	_, err = repo_model.GetUploadByUUID(t.Context(), staged.UUID)
	require.True(t, repo_model.IsErrUploadNotExist(err))
}

func TestPagesVersionOperations(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	versions := make([]*pages_model.Version, 0, 2)
	for _, content := range [][]byte{[]byte("old version"), []byte("current version")} {
		digest := sha256.Sum256(content)
		version := &pages_model.Version{RepoID: 1, TarGzSHA256: hex.EncodeToString(digest[:]), OriginType: pages_model.VersionOriginUpload}
		require.NoError(t, pages_model.InsertVersion(t.Context(), version))
		require.NoError(t, pages_content.NewContentStore().Save(1, version.TarGzSHA256, bytes.NewReader(content), int64(len(content))))
		versions = append(versions, version)
	}
	require.NoError(t, pages_model.InsertSite(t.Context(), &pages_model.Site{
		RepoID: 1, Enabled: true, SourceType: pages_model.PublishSourceArtifact,
		CurrentVersionID: versions[1].ID, PagesUpdatedUnixNano: 1,
	}))

	postPagesVersion(t, url.Values{
		"action": {"update-version"}, "version_id": {strconv.FormatInt(versions[1].ID, 10)},
		"comment": {" release candidate "}, "keep_forever": {"true"},
	})
	current, _, err := pages_model.GetVersionByID(t.Context(), versions[1].ID)
	require.NoError(t, err)
	require.Equal(t, "release candidate", current.Comment)
	require.True(t, current.KeepForever)
	site, _, err := pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, site.PagesUpdatedUnixNano)

	postPagesVersion(t, url.Values{"action": {"restore-version"}, "version_id": {strconv.FormatInt(versions[0].ID, 10)}})
	site, _, err = pages_model.GetSiteByRepoID(t.Context(), 1)
	require.NoError(t, err)
	require.Equal(t, versions[0].ID, site.CurrentVersionID)

	postPagesVersion(t, url.Values{"action": {"delete-version"}, "version_id": {strconv.FormatInt(versions[1].ID, 10)}})
	_, has, err := pages_model.GetVersionByID(t.Context(), versions[1].ID)
	require.NoError(t, err)
	require.False(t, has)
}

func TestPagesVersionPagination(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	defer test.MockVariableValue(&setting.UI.ExplorePagingNum, 1)()
	site, err := pages_service.SaveSiteSettings(t.Context(), 1, pages_service.SiteSettings{Enabled: true, SourceType: pages_model.PublishSourceArtifact})
	require.NoError(t, err)
	run := &actions_model.ActionRun{RepoID: 1, Index: 1001, WorkflowID: "pages.yaml", Status: actions_model.StatusSuccess}
	require.NoError(t, db.Insert(t.Context(), run))
	history := &pages_model.Version{RepoID: 1, TarGzSHA256: strings.Repeat("a", 64), OriginType: pages_model.VersionOriginActions, OriginActionRunID: run.ID}
	current := &pages_model.Version{
		RepoID: 1, TarGzSHA256: strings.Repeat("b", 64), OriginType: pages_model.VersionOriginUpload,
		Comment: "current release", KeepForever: true,
	}
	require.NoError(t, db.Insert(t.Context(), history, current))
	site.CurrentVersionID = current.ID
	require.NoError(t, pages_model.UpdateSite(t.Context(), site))

	loadPage := func(page string) pagesVersionView {
		t.Helper()
		ctx, _ := contexttest.MockContext(t, "GET /user2/repo1/settings/pages/versions")
		contexttest.LoadUser(t, ctx, 2)
		contexttest.LoadRepo(t, ctx, 1)
		ctx.Req.Form.Set("page", page)
		PagesVersions(ctx)
		require.Equal(t, http.StatusOK, ctx.Resp.WrittenStatus())
		require.EqualValues(t, 2, ctx.Data["Total"])
		versions, ok := ctx.Data["PagesVersions"].([]pagesVersionView)
		require.True(t, ok)
		require.Len(t, versions, 1)
		return versions[0]
	}
	first := loadPage("1")
	require.True(t, first.Current)
	require.Equal(t, current.ID, first.ID)
	require.Equal(t, current.Comment, first.Comment)
	require.True(t, first.KeepForever)
	second := loadPage("2")
	require.False(t, second.Current)
	require.Equal(t, history.ID, second.ID)
	require.Equal(t, "/user2/repo1/actions/runs/"+strconv.FormatInt(run.ID, 10), second.OriginURL)
}
