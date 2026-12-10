// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package internal

import (
	"bytes"
	"html/template"
	"io"
	"slices"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
)

var ErrRenderedContentTooLarge = util.ErrorWrap(util.ErrContentTooLarge, "rendered content too large")

func MaxRenderedContentSize() int64 {
	return setting.UI.MaxDisplayFileSize * 3
}

type finalProcessor struct {
	renderInternal *RenderInternal
	extraHeadHTML  template.HTML

	output   io.Writer
	buf      bytes.Buffer
	tooLarge bool
}

func (p *finalProcessor) Write(data []byte) (int, error) {
	// renderers can't bound the whole document, e.g.: a notebook renders each cell separately
	if p.tooLarge || int64(p.buf.Len())+int64(len(data)) > MaxRenderedContentSize() {
		p.tooLarge, p.buf = true, bytes.Buffer{}
		return 0, ErrRenderedContentTooLarge
	}
	return p.buf.Write(data)
}

func (p *finalProcessor) Close() error {
	if p.tooLarge {
		return ErrRenderedContentTooLarge // don't output the incomplete content
	}
	buf := p.buf.Bytes() // no streaming by design, detecting HTML needs the whole content
	buf = bytes.ReplaceAll(buf, []byte(` data-attr-class="`+p.renderInternal.secureIDPrefix), []byte(` class="`))

	if p.extraHeadHTML != "" {
		trimmed := bytes.TrimSpace(buf)
		if len(trimmed) != 0 && trimmed[0] == '<' && trimmed[len(trimmed)-1] == '>' && bytes.Index(trimmed, []byte(`</`)) > 0 {
			const head = "<head>"
			insertAt := 0
			if pos := bytes.Index(buf, []byte(head)); pos >= 0 {
				insertAt = pos + len(head)
			}
			buf = slices.Insert(buf, insertAt, []byte(p.extraHeadHTML)...)
		}
	}
	_, err := p.output.Write(buf)
	return err
}
