// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package migrations

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	base "gitea.dev/modules/migration"
	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigrationHTTPTransportRetryAfter(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			w.Header().Set("Retry-After", time.Now().UTC().Format(http.TimeFormat))
			w.WriteHeader(http.StatusForbidden)
		case 3:
			w.WriteHeader(http.StatusTooManyRequests)
		default:
			_, _ = io.Copy(w, r.Body)
		}
	}))
	defer server.Close()

	client := &http.Client{Transport: retryAfterTransport{RoundTripper: getMigrationTransport(), backoff: time.Nanosecond}}
	resp, err := client.Post(server.URL, "text/plain", strings.NewReader("payload"))
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "payload", string(body))
	assert.EqualValues(t, 4, requests.Load())
}

func TestAuthTransportSendsCredentialsToSameHostOnly(t *testing.T) {
	for _, testCase := range []struct{ baseURL, target, expected string }{
		{"http://source.example/sub", "https://source.example/api", "token secret"},
		{"https://source.example", "https://source.example/api", "token secret"},
		{"https://source.example", "http://source.example/api", ""},
		{"https://source.example", "https://other.example/api", ""},
		{"https://source.example:3000", "https://source.example:8443/api", ""},
	} {
		req, err := http.NewRequest(http.MethodGet, testCase.target, nil)
		require.NoError(t, err)
		resp, err := authTransport(roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			assert.Equal(t, testCase.expected, req.Header.Get("Authorization"), testCase.target)
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		}), testCase.baseURL, "token secret").RoundTrip(req)
		require.NoError(t, err)
		resp.Body.Close()
		assert.Empty(t, req.Header.Get("Authorization"))
	}
}

func TestMigrationAPIResponseLimit(t *testing.T) {
	// each "{}" counts as one container plus one separator, so 500k of them exceed the 1M element cap
	body := "[" + strings.Repeat("{},", 500*1000) + "{}]"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/version") {
			_, _ = io.WriteString(w, `{"version":"1.27.0"}`)
			return
		} else if strings.HasSuffix(r.URL.Path, "/projects/owner/repo") {
			_, _ = io.WriteString(w, `{"id":1}`)
			return
		}
		_, _ = io.WriteString(w, util.Iif(r.FormValue("page") == "2", "[]", body))
	}))
	defer server.Close()

	ctx := t.Context()
	github, err := NewGithubDownloaderV3(ctx, server.URL, "", "", "", "owner", "repo")
	require.NoError(t, err)
	gitea, err := NewGiteaDownloader(ctx, server.URL, "owner/repo", "", "", "")
	require.NoError(t, err)
	gitlab, err := NewGitlabDownloader(ctx, server.URL, "owner/repo", "")
	require.NoError(t, err)
	for name, downloader := range map[string]base.Downloader{
		"github": github,
		"gitea":  gitea,
		"gitlab": gitlab,
		"gogs":   NewGogsDownloader(ctx, server.URL, "", "", "", "owner", "repo"),
	} {
		_, err := downloader.GetLabels(ctx)
		assert.ErrorContains(t, err, "too many elements", name)
	}

	for name, client := range map[string]*http.Client{"gitea": gitea.httpClient, "gitlab": gitlab.client.HTTPClient()} {
		asset, err := downloadAsset(ctx, client, server.URL)
		require.NoError(t, err, name)
		content, err := io.ReadAll(asset)
		asset.Close()
		assert.NoError(t, err, name)
		assert.Len(t, content, len(body), name)
	}
	asset, _, err := github.getClient().Repositories.DownloadReleaseAsset(ctx, "owner", "repo", 1, nil)
	require.NoError(t, err)
	defer asset.Close()
	content, err := io.ReadAll(asset)
	assert.NoError(t, err)
	assert.Len(t, content, len(body))
}
