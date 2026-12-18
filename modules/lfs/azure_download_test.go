// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package lfs

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"gitea.dev/modules/json"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHTTPClientDownloadAuthAndAccept(t *testing.T) {
	defer test.MockVariableValue(&setting.LFSClient.BatchOperationConcurrency, 1)()

	basicAuth := "Basic dXNlcjpzZWNyZXQ=" // user:secret

	cases := []struct {
		name       string
		endpoint   string
		href       string
		linkHeader map[string]string
		wantAuth   string
		wantAccept string
	}{
		{
			name:       "dev.azure.com",
			endpoint:   "https://user:secret@dev.azure.com/org/project/_git/repo.git/info/lfs",
			href:       "https://dev.azure.com/org/object",
			wantAuth:   basicAuth,
			wantAccept: "application/vnd.git-lfs",
		},
		{
			name:       "visualstudio.com",
			endpoint:   "https://user:secret@org.visualstudio.com/project/_git/repo.git/info/lfs",
			href:       "https://org.visualstudio.com/object",
			wantAuth:   basicAuth,
			wantAccept: "application/vnd.git-lfs",
		},
		{
			name:       "authorization from the server is kept",
			endpoint:   "https://user:secret@dev.azure.com/org/project/_git/repo.git/info/lfs",
			href:       "https://dev.azure.com/org/object",
			linkHeader: map[string]string{"Authorization": "Bearer from-server"},
			wantAuth:   "Bearer from-server",
			wantAccept: "application/vnd.git-lfs",
		},
		{
			name:       "no credentials to another host",
			endpoint:   "https://user:secret@dev.azure.com/org/project/_git/repo.git/info/lfs",
			href:       "https://storage.example.com/object",
			wantAccept: AcceptHeader,
		},
		{
			name:       "no credentials over plain http",
			endpoint:   "https://user:secret@dev.azure.com/org/project/_git/repo.git/info/lfs",
			href:       "http://dev.azure.com/org/object",
			wantAccept: AcceptHeader,
		},
		{
			name:       "other servers are unchanged",
			endpoint:   "https://user:secret@git.example.com/owner/repo.git/info/lfs",
			href:       "https://git.example.com/object",
			wantAccept: AcceptHeader,
		},
		{
			name:       "lookalike host",
			endpoint:   "https://user:secret@evilvisualstudio.com/repo.git/info/lfs",
			href:       "https://evilvisualstudio.com/object",
			wantAccept: AcceptHeader,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			downloaded := false
			transport := RoundTripFunc(func(req *http.Request) *http.Response {
				if strings.HasSuffix(req.URL.Path, "/objects/batch") {
					body, err := json.Marshal(&BatchResponse{Objects: []*ObjectResponse{{
						Actions: map[string]*Link{"download": {Href: c.href, Header: c.linkHeader}},
					}}})
					assert.NoError(t, err)
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body)))}
				}
				downloaded = true
				assert.Equal(t, c.wantAuth, req.Header.Get("Authorization"))
				assert.Equal(t, c.wantAccept, req.Header.Get("Accept"))
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("dummy"))}
			})

			endpoint, err := url.Parse(c.endpoint)
			require.NoError(t, err)

			err = newHTTPClient(endpoint, transport).Download(t.Context(), "", []Pointer{{Oid: "oid", Size: 5}}, func(_ Pointer, content io.ReadCloser, objectError error) error {
				assert.NoError(t, objectError)
				return content.Close()
			})
			assert.NoError(t, err)
			assert.True(t, downloaded)
		})
	}
}
