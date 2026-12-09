// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package markup

import (
	"io"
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

type brokenPipeRenderer struct{ Renderer }

func (brokenPipeRenderer) Name() string { return "broken-pipe" }
func (brokenPipeRenderer) Render(_ctx *RenderContext, _input io.Reader, output io.Writer) error {
	for {
		if _, err := output.Write([]byte("<p>aaaa</p>")); err != nil {
			return io.ErrClosedPipe
		}
	}
}

func TestRenderTooLargeAfterBrokenPipe(t *testing.T) {
	defer test.MockVariableValue(&setting.UI.MaxDisplayFileSize, 100)()
	assert.ErrorIs(t, RenderWithRenderer(NewRenderContext(t.Context()), brokenPipeRenderer{}, nil, io.Discard), ErrRenderedContentTooLarge)
}
