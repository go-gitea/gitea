// Copyright 2023 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package httplib

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitea.dev/modules/typesniffer"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingFile struct {
	*os.File
	read int
}

func (f *countingFile) Read(p []byte) (int, error) {
	n, err := f.File.Read(p)
	f.read += n
	return n, err
}

func TestServeUserContent(t *testing.T) {
	data := strings.Repeat("0123456789abcdef", 128)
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
				rangeStr           string
				ifRange            string
				expectedStatusCode int
				expectedContent    string
			}{
				{"", "", http.StatusOK, data},
				{"0-", "", http.StatusPartialContent, data},
				{"1-3", "", http.StatusPartialContent, data[1 : 3+1]},
				{"2048-", "", http.StatusRequestedRangeNotSatisfiable, ""},
				{"1-99999", "", http.StatusPartialContent, data[1:]},
				{"-99999", "", http.StatusPartialContent, data},
				{"-0", "", http.StatusRequestedRangeNotSatisfiable, ""},
				{"-3", `"blob-1"`, http.StatusPartialContent, data[len(data)-3:]},
				{"-3", `"blob-0"`, http.StatusOK, data},
				{"-3", `W/"blob-1"`, http.StatusOK, data},
				{"-3", lastModified.Format(http.TimeFormat), http.StatusPartialContent, data[len(data)-3:]},
				{"-3", lastModified.Add(-time.Hour).Format(http.TimeFormat), http.StatusOK, data},
			} {
				t.Run("_range_"+tc.rangeStr+"_if_"+tc.ifRange, func(t *testing.T) {
					r := &http.Request{Header: http.Header{"If-Range": {tc.ifRange}}, Form: url.Values{}}
					if tc.rangeStr != "" {
						r.Header.Set("Range", "bytes="+tc.rangeStr)
					}
					w := httptest.NewRecorder()
					w.Header().Set("ETag", `"blob-1"`)
					if source == "file" {
						osFile, err := os.Open(tmpFile)
						require.NoError(t, err)
						defer osFile.Close()
						file := &countingFile{File: osFile}
						ServeUserContentByFile(r, w, file, ServeHeaderOptions{})
						assert.LessOrEqual(t, file.read, mimeDetectionBufferLen+len(tc.expectedContent))
					} else {
						ServeUserContentByReader(r, w, int64(len(data)), bytes.NewBufferString(data), ServeHeaderOptions{LastModified: lastModified})
					}
					assert.Equal(t, tc.expectedStatusCode, w.Code)
					if tc.expectedStatusCode == http.StatusPartialContent || tc.expectedStatusCode == http.StatusOK {
						assert.Equal(t, strconv.Itoa(len(tc.expectedContent)), w.Header().Get("Content-Length"))
						assert.Equal(t, tc.expectedContent, w.Body.String())
					}
				})
			}
		})
	}
}

func TestServeSetHeaderContentRelated(t *testing.T) {
	cases := []struct {
		contentType string
		csp         string
	}{
		{"", serveHeaderCspDefault},
		{"any", serveHeaderCspDefault},
		{"application/pdf", serveHeaderCspPdf},
		{"application/pdf; charset=binary", serveHeaderCspPdf},
		{"audio/mp4", serveHeaderCspAudioVideo},
		{"video/ogg; codecs=theora", serveHeaderCspAudioVideo},
		{"video/mp4;,text/html", serveHeaderCspDefault},
		{typesniffer.MimeTypeImageSvg, serveHeaderCspDefault},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		serveSetHeaderContentRelated(w, c.contentType)
		csp := w.Header().Get("Content-Security-Policy")
		assert.Equal(t, c.csp, csp, "content-type: %s", c.contentType)
		assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options")) // it should always be there
	}

	// make sure sandboxed
	require.Contains(t, serveHeaderCspDefault, "sandbox")
	require.NotContains(t, serveHeaderCspDefault, "allow-same-origin")
}

func TestServeSetHeaders(t *testing.T) {
	w := httptest.NewRecorder()
	ServeSetHeaders(w, ServeHeaderOptions{Filename: "foo.zip"})
	assert.Equal(t, "attachment; filename=foo.zip", w.Header().Get("Content-Disposition"))
	ServeSetHeaders(w, ServeHeaderOptions{Filename: "foo.zip", ContentDisposition: ContentDispositionInline})
	assert.Equal(t, "inline; filename=foo.zip", w.Header().Get("Content-Disposition"))
}
