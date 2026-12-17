// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package common

import (
	"strings"
	"testing"

	"gitea.dev/modules/typesniffer"

	"github.com/stretchr/testify/assert"
)

func TestPreviewContentType(t *testing.T) {
	sniffedText := typesniffer.FromContentType("text/plain; charset=utf-8")
	assert.Equal(t, "text/html; charset=utf-8", previewContentType("index.HTM", sniffedText))
	assert.Equal(t, "text/css; charset=utf-8", previewContentType("style.css", sniffedText))
	assert.Equal(t, "text/javascript; charset=utf-8", previewContentType("script.mjs", sniffedText))
	assert.Equal(t, "text/plain; charset=utf-8", previewContentType("output.txt", sniffedText))
	assert.Equal(t, "image/png", previewContentType("image.txt", typesniffer.FromContentType("image/png")))
}

func TestInsertPreviewHelperScript(t *testing.T) {
	cases := []struct {
		in            string
		before, after string
	}{
		{
			in:     "any",
			before: "",
			after:  "any",
		},
		{
			in:     "<Head >any</head>",
			before: "<Head >",
			after:  "any</head>",
		},
		{
			in:     "any<Body >",
			before: "any<head>",
			after:  "</head><Body >",
		},
		{
			in:     "<Html >any</html>",
			before: "<Html ><head>",
			after:  "</head>any</html>",
		},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			out := string(insertPreviewHelperScript([]byte(c.in)))
			out, ok := strings.CutPrefix(out, c.before)
			assert.True(t, ok, "expect prefix %q for input %q", c.before, c.in)
			out, ok = strings.CutSuffix(out, c.after)
			assert.True(t, ok, "expect suffix %q for input %q", c.after, c.in)
			assert.True(t, strings.HasPrefix(out, "<script "))
			assert.True(t, strings.HasSuffix(out, "</script>"))
		})
	}
}
