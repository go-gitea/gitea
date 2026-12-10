// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/test"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderIFrame(t *testing.T) {
	ctx := NewRenderContext(t.Context()).
		WithRelativePath("tree-path").
		WithMetas(map[string]string{"user": "test-owner", "repo": "test-repo", "RefTypeNameSubURL": "src/branch/master"})

	// iframe doesn't need sandbox, the sandbox is set in render's response header
	sb := &strings.Builder{}
	require.NoError(t, RenderIFrame(ctx, &ExternalRendererOptions{ContentSandbox: "any"}, sb))
	assert.Equal(t, `<iframe data-src="/test-owner/test-repo/render/src/branch/master/tree-path" data-global-init="initExternalRenderIframe" class="external-render-iframe"></iframe>`, sb.String())
}

type brokenPipeRenderer struct {
	Renderer
	options ExternalRendererOptions
}

func (brokenPipeRenderer) Name() string { return "broken-pipe" }
func (r brokenPipeRenderer) GetExternalRendererOptions() ExternalRendererOptions {
	return r.options
}

func (brokenPipeRenderer) Render(_ctx *RenderContext, input io.Reader, output io.Writer) error {
	_, _ = io.Copy(output, input)
	return io.ErrClosedPipe
}

func TestRenderErrorDoesNotWrite(t *testing.T) {
	defer test.MockVariableValue(&setting.UI.MaxDisplayFileSize, 100)()
	for _, options := range []ExternalRendererOptions{{}, {SanitizerDisabled: true}} {
		out := &httptest.ResponseRecorder{}
		render := func(content string) error {
			return RenderWithRenderer(NewRenderContext(t.Context()), brokenPipeRenderer{options: options}, strings.NewReader(content), out)
		}
		assert.ErrorIs(t, render("<p>partial result</p>"), io.ErrClosedPipe)
		assert.ErrorIs(t, render(strings.Repeat("x", 301)), ErrRenderedContentTooLarge)
		assert.Zero(t, out.Code)
	}
}
