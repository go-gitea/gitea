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

type copyRenderer struct {
	Renderer
	options ExternalRendererOptions
	err     error
}

func (copyRenderer) Name() string { return "copy" }
func (r copyRenderer) GetExternalRendererOptions() ExternalRendererOptions {
	return r.options
}

func (r copyRenderer) Render(_ *RenderContext, input io.Reader, output io.Writer) error {
	if _, err := io.Copy(output, input); err != nil {
		return err
	}
	return r.err
}

func TestRenderErrorDoesNotWrite(t *testing.T) {
	defer test.MockVariableValue(&setting.UI.MaxDisplayFileSize, 100)()
	for _, options := range []ExternalRendererOptions{{}, {SanitizerDisabled: true}} {
		var out strings.Builder
		render := func(content string, renderErr error) error {
			return RenderWithRenderer(NewRenderContext(t.Context()), copyRenderer{options: options, err: renderErr}, strings.NewReader(content), &out)
		}
		assert.ErrorIs(t, render("<p>partial result</p>", assert.AnError), assert.AnError)
		// larger than the pipe reads, the renderer itself only sees a closed pipe
		assert.ErrorIs(t, render(strings.Repeat("<b>x</b>", 64*1024), nil), ErrRenderedContentTooLarge)
		assert.Empty(t, out.String())
	}
}
