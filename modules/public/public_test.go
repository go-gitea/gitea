// Copyright 2020 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package public

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"gitea.dev/modules/container"

	"github.com/stretchr/testify/assert"
)

func TestParseAcceptEncoding(t *testing.T) {
	kases := []struct {
		Header   string
		Expected container.Set[string]
	}{
		{
			Header:   "deflate, gzip;q=1.0, *;q=0.5",
			Expected: container.SetOf("deflate", "gzip"),
		},
		{
			Header:   " gzip, deflate, br",
			Expected: container.SetOf("deflate", "gzip", "br"),
		},
	}

	for _, kase := range kases {
		t.Run(kase.Header, func(t *testing.T) {
			assert.Equal(t, kase.Expected, parseAcceptEncoding(kase.Header))
		})
	}
}

func TestHandleRequestServesIndexFile(t *testing.T) {
	assetFS := http.FS(fstest.MapFS{
		"assets/app/index.html": {Data: []byte("<html>app index</html>")},
		"assets/empty":          {Mode: fs.ModeDir},
		"assets/plain.txt":      {Data: []byte("plain")},
	})

	cases := []struct {
		Path             string
		ExpectedStatus   int
		ExpectedLocation string
		ExpectedBody     string
	}{
		{Path: "/assets/app", ExpectedStatus: http.StatusMovedPermanently, ExpectedLocation: "/assets/app/"},
		{Path: "/assets/app?x=1", ExpectedStatus: http.StatusMovedPermanently, ExpectedLocation: "/assets/app/?x=1"},
		{Path: "/assets/app/", ExpectedStatus: http.StatusOK, ExpectedBody: "<html>app index</html>"},
		{Path: "/assets/app/index.html", ExpectedStatus: http.StatusOK, ExpectedBody: "<html>app index</html>"},
		{Path: "/assets/empty", ExpectedStatus: http.StatusNotFound},
		{Path: "/assets/empty/", ExpectedStatus: http.StatusNotFound},
		{Path: "/assets/missing/", ExpectedStatus: http.StatusNotFound},
		{Path: "/assets/plain.txt", ExpectedStatus: http.StatusOK, ExpectedBody: "plain"},
	}

	for _, kase := range cases {
		t.Run(kase.Path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, kase.Path, nil)
			rec := httptest.NewRecorder()
			handleRequest(rec, req, assetFS, req.URL.Path)
			assert.Equal(t, kase.ExpectedStatus, rec.Code)
			if kase.ExpectedLocation != "" {
				assert.Equal(t, kase.ExpectedLocation, rec.Header().Get("Location"))
			}
			if kase.ExpectedBody != "" {
				assert.Equal(t, kase.ExpectedBody, rec.Body.String())
			}
		})
	}

	req := httptest.NewRequest(http.MethodGet, "/assets/app/", nil)
	rec := httptest.NewRecorder()
	handleRequest(rec, req, assetFS, req.URL.Path)
	assert.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"))
}
