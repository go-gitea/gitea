// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package backend

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"gitea.dev/modules/lfs"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	transfer "github.com/charmbracelet/git-lfs-transfer/transfer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToInternalLFSURL(t *testing.T) {
	defer test.MockVariableValue(&setting.LocalURL, "http://localurl/")()
	defer test.MockVariableValue(&setting.AppSubURL, "/sub")()
	cases := []struct {
		url      string
		expected string
	}{
		{"http://appurl/any", ""},
		{"http://appurl/sub/any", ""},
		{"http://appurl/sub/owner/repo/any", ""},
		{"http://appurl/sub/owner/repo/info/any", ""},
		{"http://appurl/sub/owner/repo/info/lfs/any", "http://localurl/api/internal/repo/owner/repo/info/lfs/any"},
	}
	for _, c := range cases {
		assert.Equal(t, c.expected, toInternalLFSURL(c.url), c.url)
	}
}

func TestIsInternalLFSURL(t *testing.T) {
	defer test.MockVariableValue(&setting.LocalURL, "http://localurl/")()
	defer test.MockVariableValue(&setting.InternalToken, "mock-token")()
	cases := []struct {
		url      string
		expected bool
	}{
		{"", false},
		{"http://otherurl/api/internal/repo/owner/repo/info/lfs/any", false},
		{"http://localurl/api/internal/repo/owner/repo/info/lfs/any", true},
		{"http://localurl/api/internal/repo/owner/repo/info", false},
		{"http://localurl/api/internal/misc/owner/repo/info/lfs/any", false},
		{"http://localurl/api/internal/owner/repo/info/lfs/any", false},
		{"http://localurl/api/internal/foo/bar", false},
	}
	for _, c := range cases {
		req, err := newInternalRequestLFS(t.Context(), c.url, "GET", nil, nil)
		if c.expected {
			assert.NoError(t, err, c.url)
			assert.NotNil(t, req, c.url)
		} else {
			assert.Error(t, err, c.url)
			assert.Nil(t, req, c.url)
		}
		assert.Equal(t, c.expected, isInternalLFSURL(c.url), c.url)
	}
}

type testLogger struct{}

func (testLogger) Log(string, ...any) {}

func TestDownloadWithExternalHref(t *testing.T) {
	// when the LFS storage serves objects directly (SERVE_DIRECT), the batch API
	// returns a presigned object-storage URL as the download href, the backend
	// must download from the internal endpoint instead of fetching that URL
	oid := "0123456789012345678901234567890123456789"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/internal/repo/user2/repo1.git/info/lfs/objects/"+oid, r.URL.Path)
		w.Header().Set("X-Gitea-LFS-Content-Length", "10")
		_, _ = w.Write([]byte("0123456789"))
	}))
	defer srv.Close()

	defer test.MockVariableValue(&setting.LocalURL, srv.URL+"/")()
	defer test.MockVariableValue(&setting.InternalToken, "mock-token")()

	backend, err := New(t.Context(), "api/internal/repo/user2/repo1.git/info/lfs", "download", "authtoken", testLogger{})
	require.NoError(t, err)

	idMap := map[string]*lfs.Link{actionDownload: {Href: "https://s3.example.com/bucket/lfs/" + oid + "?X-Amz-Signature=xyz"}}
	idMapBytes, err := json.Marshal(idMap)
	require.NoError(t, err)
	args := transfer.Args{argID: base64.StdEncoding.EncodeToString(idMapBytes)}

	rc, size, err := backend.Download(oid, args)
	require.NoError(t, err)
	defer rc.Close()
	content, err := io.ReadAll(rc)
	require.NoError(t, err)
	assert.Equal(t, "0123456789", string(content))
	assert.Equal(t, int64(10), size)
}
