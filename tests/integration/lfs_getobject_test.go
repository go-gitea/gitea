// Copyright 2019 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"bytes"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"gitea.dev/models/auth"
	git_model "gitea.dev/models/git"
	repo_model "gitea.dev/models/repo"
	"gitea.dev/modules/lfs"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/storage"
	"gitea.dev/modules/test"
	"gitea.dev/routers/web"
	"gitea.dev/tests"

	gzipp "github.com/klauspost/compress/gzip"
	"github.com/stretchr/testify/assert"
)

func storeObjectInRepo(t *testing.T, repositoryID int64, content string) string {
	t.Helper()
	pointer, err := lfs.GeneratePointer(strings.NewReader(content))
	assert.NoError(t, err)

	_, err = git_model.NewLFSMetaObject(t.Context(), repositoryID, pointer)
	assert.NoError(t, err)
	err = lfs.NewContentStore().Put(pointer, strings.NewReader(content))
	assert.NoError(t, err)
	return pointer.Oid
}

func storeAndGetLfsToken(t *testing.T, content string, extraHeader *http.Header, expectedStatus int, ts ...auth.AccessTokenScope) *httptest.ResponseRecorder {
	repo, err := repo_model.GetRepositoryByOwnerAndName(t.Context(), "user2", "repo1")
	assert.NoError(t, err)
	oid := storeObjectInRepo(t, repo.ID, content)
	defer git_model.RemoveLFSMetaObjectByOid(t.Context(), repo.ID, oid)

	token := getUserToken(t, "user2", ts...)

	// Request OID
	req := NewRequest(t, "GET", "/user2/repo1.git/info/lfs/objects/"+oid+"/test")
	req.Header.Set("Accept-Encoding", "gzip")
	req.SetBasicAuth("user2", token)
	if extraHeader != nil {
		for key, values := range *extraHeader {
			for _, value := range values {
				req.Header.Add(key, value)
			}
		}
	}

	resp := MakeRequest(t, req, expectedStatus)

	return resp
}

func storeAndGetLfs(t *testing.T, content string, extraHeader *http.Header, expectedStatus int) *httptest.ResponseRecorder {
	repo, err := repo_model.GetRepositoryByOwnerAndName(t.Context(), "user2", "repo1")
	assert.NoError(t, err)
	oid := storeObjectInRepo(t, repo.ID, content)
	defer git_model.RemoveLFSMetaObjectByOid(t.Context(), repo.ID, oid)

	session := loginUser(t, "user2")

	// Request OID
	req := NewRequest(t, "GET", "/user2/repo1.git/info/lfs/objects/"+oid+"/test")
	req.Header.Set("Accept-Encoding", "gzip")
	if extraHeader != nil {
		for key, values := range *extraHeader {
			for _, value := range values {
				req.Header.Add(key, value)
			}
		}
	}

	resp := session.MakeRequest(t, req, expectedStatus)

	return resp
}

func checkResponseTestContentEncoding(t *testing.T, content string, resp *httptest.ResponseRecorder, expectGzip bool) {
	contentEncoding := resp.Header().Get("Content-Encoding")
	if !expectGzip || !setting.EnableGzip {
		assert.NotContains(t, contentEncoding, "gzip")
		assert.Equal(t, content, resp.Body.String())
	} else {
		assert.Contains(t, contentEncoding, "gzip")
		gzipReader, err := gzipp.NewReader(resp.Body)
		assert.NoError(t, err)
		result, err := io.ReadAll(gzipReader)
		assert.NoError(t, err)
		assert.Equal(t, content, string(result))
	}
}

func TestLFSGetObject(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	t.Run("GetLFSSmall", testGetLFSSmall)
	t.Run("GetLFSSmallToken", testGetLFSSmallToken)
	t.Run("GetLFSSmallTokenFail", testGetLFSSmallTokenFail)
	t.Run("GetLFSLarge", testGetLFSLarge)
	t.Run("GetLFSGzip", testGetLFSGzip)
	t.Run("GetLFSZip", testGetLFSZip)
	t.Run("GetLFSRangeNo", testGetLFSRangeNo)
	t.Run("GetLFSRange", testGetLFSRange)
	t.Run("GetLFSServeDirect", testGetLFSServeDirect)
}

// serveDirectLFSStorage wraps the real LFS storage and pretends to support signed direct URLs
type serveDirectLFSStorage struct {
	storage.ObjectStorage
}

func (s serveDirectLFSStorage) ServeDirectURL(path, name, method string, _ *storage.ServeDirectOptions) (*url.URL, error) {
	return &url.URL{Scheme: "https", Host: "object-storage.example.com", Path: "/" + path, RawQuery: url.Values{"name": {name}, "method": {method}}.Encode()}, nil
}

func testGetLFSServeDirect(t *testing.T) {
	serveDirectSetting := *setting.LFS.Storage
	serveDirectSetting.Type = setting.S3StorageType
	serveDirectSetting.S3Config.ServeDirect = true
	defer test.MockVariableValue(&setting.LFS.Storage, &serveDirectSetting)()
	defer test.MockVariableValue(&storage.LFS, storage.ObjectStorage(serveDirectLFSStorage{storage.LFS}))()

	repo, err := repo_model.GetRepositoryByOwnerAndName(t.Context(), "user2", "repo1")
	assert.NoError(t, err)
	content := "A file served directly from the object storage\n"
	oid := storeObjectInRepo(t, repo.ID, content)
	defer git_model.RemoveLFSMetaObjectByOid(t.Context(), repo.ID, oid)
	relativePath := lfs.Pointer{Oid: oid}.RelativePath()

	session := loginUser(t, "user2")

	t.Run("WithoutFilename", func(t *testing.T) {
		req := NewRequest(t, "GET", "/user2/repo1.git/info/lfs/objects/"+oid)
		resp := session.MakeRequest(t, req, http.StatusSeeOther)
		u, err := url.Parse(resp.Header().Get("Location"))
		assert.NoError(t, err)
		assert.Equal(t, "object-storage.example.com", u.Host)
		assert.Equal(t, "/"+relativePath, u.Path)
		assert.Equal(t, oid, u.Query().Get("name"))
		assert.Equal(t, http.MethodGet, u.Query().Get("method"))
	})

	t.Run("WithFilename", func(t *testing.T) {
		req := NewRequest(t, "GET", "/user2/repo1.git/info/lfs/objects/"+oid+"/"+base64.RawURLEncoding.EncodeToString([]byte("file.bin")))
		resp := session.MakeRequest(t, req, http.StatusSeeOther)
		u, err := url.Parse(resp.Header().Get("Location"))
		assert.NoError(t, err)
		assert.Equal(t, "file.bin", u.Query().Get("name"))
	})

	t.Run("InternalRequest", func(t *testing.T) {
		req := NewRequest(t, "GET", "/api/internal/repo/user2/repo1.git/info/lfs/objects/"+oid).
			SetHeader("X-Gitea-Internal-Auth", "Bearer "+setting.InternalToken)
		resp := MakeRequest(t, req, http.StatusOK)
		assert.Equal(t, content, resp.Body.String())
	})
}

func testGetLFSSmall(t *testing.T) {
	content := "A very small file\n"
	resp := storeAndGetLfs(t, content, nil, http.StatusOK)
	checkResponseTestContentEncoding(t, content, resp, false)
}

func testGetLFSSmallToken(t *testing.T) {
	content := "A very small file\n"
	resp := storeAndGetLfsToken(t, content, nil, http.StatusOK, auth.AccessTokenScopePublicOnly, auth.AccessTokenScopeReadRepository)
	checkResponseTestContentEncoding(t, content, resp, false)
}

func testGetLFSSmallTokenFail(t *testing.T) {
	content := "A very small file\n"
	storeAndGetLfsToken(t, content, nil, http.StatusForbidden, auth.AccessTokenScopeReadNotification)
}

func testGetLFSLarge(t *testing.T) {
	content := strings.Repeat("a", web.GzipMinSize*10)
	resp := storeAndGetLfs(t, content, nil, http.StatusOK)
	checkResponseTestContentEncoding(t, content, resp, true)
}

func testGetLFSGzip(t *testing.T) {
	s := strings.Repeat("a", web.GzipMinSize*10)
	outputBuffer := &bytes.Buffer{}
	gzipWriter := gzipp.NewWriter(outputBuffer)
	_, _ = gzipWriter.Write([]byte(s))
	_ = gzipWriter.Close()
	content := outputBuffer.String()
	resp := storeAndGetLfs(t, content, nil, http.StatusOK)
	checkResponseTestContentEncoding(t, content, resp, false)
}

func testGetLFSZip(t *testing.T) {
	b := strings.Repeat("a", web.GzipMinSize*10)
	content := test.WriteZipArchive(map[string]string{"default": b}).String()
	resp := storeAndGetLfs(t, content, nil, http.StatusOK)
	checkResponseTestContentEncoding(t, content, resp, false)
}

func testGetLFSRangeNo(t *testing.T) {
	content := "123456789\n"
	resp := storeAndGetLfs(t, content, nil, http.StatusOK)
	assert.Equal(t, content, resp.Body.String())
}

func testGetLFSRange(t *testing.T) {
	content := "123456789\n"

	cases := []struct {
		in     string
		out    string
		status int
	}{
		{"bytes=0-0", "1", http.StatusPartialContent},
		{"bytes=0-1", "12", http.StatusPartialContent},
		{"bytes=1-1", "2", http.StatusPartialContent},
		{"bytes=1-3", "234", http.StatusPartialContent},
		{"bytes=1-", "23456789\n", http.StatusPartialContent},
		{"bytes=-3", "89\n", http.StatusPartialContent},
		{"bytes=0-10", "123456789\n", http.StatusPartialContent},
		// end-range bigger than length-1 is ignored
		{"bytes=0-11", "123456789\n", http.StatusPartialContent},
		{"bytes=11-", "Requested Range Not Satisfiable", http.StatusRequestedRangeNotSatisfiable},
		// incorrect header value cause whole header to be ignored
		{"bytes=-", "123456789\n", http.StatusOK},
		{"bytes=1-0", "123456789\n", http.StatusOK},
		{"foobar", "123456789\n", http.StatusOK},
	}

	for _, tt := range cases {
		t.Run(tt.in, func(t *testing.T) {
			h := http.Header{
				"Range": []string{tt.in},
			}
			resp := storeAndGetLfs(t, content, &h, tt.status)
			if tt.status == http.StatusPartialContent || tt.status == http.StatusOK {
				assert.Equal(t, tt.out, resp.Body.String())
			} else {
				assert.JSONEq(t, `{"message":"`+tt.out+`"}`, resp.Body.String())
			}
		})
	}
}
