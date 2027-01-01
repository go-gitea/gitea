// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package httplib

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitea.dev/modules/typesniffer"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeUserContent(t *testing.T) {
	data := "0123" + strings.Repeat("x", mimeDetectionBufferLen) + "end"
	size := strconv.Itoa(len(data))
	lastModified := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	for _, source := range []string{"reader", "file"} {
		t.Run(source, func(t *testing.T) {
			var tmpFile string
			if source == "file" {
				tmpFile = t.TempDir() + "/test"
				assert.NoError(t, os.WriteFile(tmpFile, []byte(data), 0o644))
				assert.NoError(t, os.Chtimes(tmpFile, lastModified, lastModified))
			}
			for _, tc := range []struct {
				rangeHeader        string
				ifRange            string
				expectedStatusCode int
				expectedContent    string
			}{
				{"", "", http.StatusOK, data},
				{"Bytes=0-", "", http.StatusPartialContent, data},
				{"bytes=0-15", "", http.StatusPartialContent, data[:16]},
				{"bytes=1-", "", http.StatusPartialContent, data[1:]},
				{"bytes=1-3", "", http.StatusPartialContent, "123"},
				{"bytes=" + size + "-", "", http.StatusRequestedRangeNotSatisfiable, ""},
				{"bytes=1-99999", "", http.StatusPartialContent, data[1:]},
				{"bytes=3-1", "", http.StatusOK, data},
				{"bytes=0-1,3-4", "", http.StatusOK, data},
				{"bytes=-99999", "", http.StatusPartialContent, data},
				{"bytes=-0", "", http.StatusRequestedRangeNotSatisfiable, ""},
				{"bytes=-3", `"blob-1"`, http.StatusPartialContent, "end"},
				{"bytes=-3", `"blob-0"`, http.StatusOK, data},
				{"bytes=-3", `W/"blob-1"`, http.StatusOK, data},
				{"bytes=1-3", lastModified.Format(http.TimeFormat), http.StatusPartialContent, "123"},
				{"bytes=1-3", lastModified.Add(-time.Hour).Format(http.TimeFormat), http.StatusOK, data},
			} {
				t.Run(tc.rangeHeader+"_if_"+tc.ifRange, func(t *testing.T) {
					r := &http.Request{Method: http.MethodGet, Header: http.Header{"Range": {tc.rangeHeader}, "If-Range": {tc.ifRange}}}
					w := httptest.NewRecorder()
					w.Header().Set("ETag", `"blob-1"`)
					if source == "file" {
						seekReader, err := os.OpenFile(tmpFile, os.O_RDONLY, 0o644)
						require.NoError(t, err)
						defer seekReader.Close()
						ServeUserContentByFile(r, w, seekReader, ServeHeaderOptions{})
					} else {
						ServeUserContentByReader(r, w, int64(len(data)), bytes.NewBufferString(data), ServeHeaderOptions{LastModified: lastModified})
					}
					assert.Equal(t, tc.expectedStatusCode, w.Code)
					if tc.expectedStatusCode == http.StatusRequestedRangeNotSatisfiable {
						assert.Equal(t, "bytes */"+size, w.Header().Get("Content-Range"))
					} else {
						assert.Equal(t, strconv.Itoa(len(tc.expectedContent)), w.Header().Get("Content-Length"))
						assert.Equal(t, tc.expectedContent, w.Body.String())
					}
				})
			}
		})
	}
	t.Run("head", func(t *testing.T) {
		r := &http.Request{Method: http.MethodHead, Header: http.Header{"Range": {"bytes=1-3"}}}
		w := httptest.NewRecorder()
		ServeUserContentByReader(r, w, int64(len(data)), bytes.NewBufferString(data), ServeHeaderOptions{})
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, size, w.Header().Get("Content-Length"))
		assert.Equal(t, "bytes", w.Header().Get("Accept-Ranges"))
		assert.Empty(t, w.Body.String())
	})
}

func TestServeSetHeaderContentRelated(t *testing.T) {
	cases := []struct {
		contentType string
		csp         string
	}{
		{"", serveHeaderCspUserContent},
		{"any", serveHeaderCspUserContent},
		{"application/pdf", serveHeaderCspPdf},
		{"application/pdf; charset=binary", serveHeaderCspPdf},
		{"audio/mp4", serveHeaderCspAudioVideo},
		{"video/ogg; codecs=theora", serveHeaderCspAudioVideo},
		{"video/mp4;,text/html", serveHeaderCspUserContent},
		{typesniffer.MimeTypeImageSvg, serveHeaderCspUserContent},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		serveSetHeaderContentRelated(w, ServeHeaderOptions{ContentType: c.contentType})
		csp := w.Header().Get("Content-Security-Policy")
		assert.Equal(t, c.csp, csp, "content-type: %s", c.contentType)
		assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options")) // it should always be there
	}

	// make sure sandboxed
	require.Contains(t, serveHeaderCspUserContent, "sandbox")
	require.NotContains(t, serveHeaderCspUserContent, "allow-")
}

func TestServeSetHeaders(t *testing.T) {
	w := httptest.NewRecorder()
	ServeSetHeaders(w, ServeHeaderOptions{Filename: "foo.zip"})
	assert.Equal(t, "attachment; filename=foo.zip", w.Header().Get("Content-Disposition"))
	ServeSetHeaders(w, ServeHeaderOptions{Filename: "foo.zip", ContentDisposition: ContentDispositionInline})
	assert.Equal(t, "inline; filename=foo.zip", w.Header().Get("Content-Disposition"))
}
