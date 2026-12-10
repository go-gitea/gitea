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
	chunk  string
	writes int
}

func (brokenPipeRenderer) Name() string { return "broken-pipe" }
func (renderer brokenPipeRenderer) Render(_ctx *RenderContext, _input io.Reader, output io.Writer) error {
	for range renderer.writes {
		if _, err := io.WriteString(output, renderer.chunk); err != nil {
			break
		}
	}
	return io.ErrClosedPipe
}

func TestRenderErrorsDoNotWrite(t *testing.T) {
	defer test.MockVariableValue(&setting.UI.MaxDisplayFileSize, 100)()
	for _, test := range []struct {
		name, chunk string
		writes      int
		wantErr     error
	}{
		{"Partial", "<p>aaaa</p>", 1, io.ErrClosedPipe},
		{"Oversize", "<p>aaaa</p>", 100, ErrRenderedContentTooLarge},
		{"OversizeAtEOF", strings.Repeat("a", 301), 1, ErrRenderedContentTooLarge},
	} {
		t.Run(test.name, func(t *testing.T) {
			out := &httptest.ResponseRecorder{}
			renderer := brokenPipeRenderer{chunk: test.chunk, writes: test.writes}
			assert.ErrorIs(t, RenderWithRenderer(NewRenderContext(t.Context()), renderer, nil, out), test.wantErr)
			assert.Zero(t, out.Code)
		})
	}
}
