// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup_test

import (
	"context"
	"html/template"
	"strings"
	"testing"

	"gitea.dev/modules/markup"
	"gitea.dev/modules/markup/markdown"
	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
)

func TestRenderCodePreview(t *testing.T) {
	markup.Init(&markup.RenderHelperFuncs{
		RenderRepoFileCodePreview: func(_ context.Context, options markup.RenderCodePreviewOptions) (template.HTML, error) {
			if options.FilePath == "missing.md" {
				return "", assert.AnError
			}
			if options.FilePath == "panic.md" {
				panic("code preview panic")
			}
			return "<div>code preview</div>", nil
		},
	})
	testRender := func(input, expected string) {
		buffer, err := testRenderString(markup.NewTestRenderContext().WithMarkupType(markdown.MarkupName), input)
		assert.NoError(t, err)
		assert.Equal(t, strings.TrimSpace(expected), strings.TrimSpace(buffer))
	}
	testRender("http://localhost:3000/owner/repo/src/commit/0123456789/foo/bar.md#L10-L20", "<p><div>code preview</div></p>")
	testRender("http://other/owner/repo/src/commit/0123456789/foo/bar.md#L10-L20", `<p><a href="http://other/owner/repo/src/commit/0123456789/foo/bar.md#L10-L20" rel="nofollow">http://other/owner/repo/src/commit/0123456789/foo/bar.md#L10-L20</a></p>`)
	testRender("http://other/owner/repo/src/commit/0123456789/foo/bar.md#L10-L20 http://localhost:3000/owner/repo/src/commit/0123456789/missing.md#L1-L2 http://localhost:3000/owner/repo/src/commit/0123456789/foo/bar.md#L10-L20",
		`<p><a href="http://other/owner/repo/src/commit/0123456789/foo/bar.md#L10-L20" rel="nofollow">http://other/owner/repo/src/commit/0123456789/foo/bar.md#L10-L20</a> <a href="http://localhost:3000/owner/repo/src/commit/0123456789/missing.md#L1-L2" rel="nofollow">http://localhost:3000/owner/repo/src/commit/0123456789/missing.md#L1-L2</a> <div>code preview</div></p>`)

	rctx := markup.NewTestRenderContext().WithMarkupType(markdown.MarkupName)
	defer test.MockVariableValue(&setting.IsProd, true)()
	defer test.MockVariableValue(&setting.IsInTesting, false)()
	_, err := testRenderString(rctx, "http://localhost:3000/owner/repo/src/commit/0123456789/panic.md#L1-L2")
	assert.ErrorContains(t, err, "code preview panic")
}
