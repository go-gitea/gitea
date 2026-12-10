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

type LimitWriter struct {
	Writer   io.Writer
	size     int64
	exceeded bool
}

func (w *LimitWriter) Write(data []byte) (int, error) {
	if w.exceeded || int64(len(data)) > MaxRenderedContentSize()-w.size {
		w.exceeded = true
		return 0, ErrRenderedContentTooLarge
	}
	n, err := w.Writer.Write(data)
	w.size += int64(n)
	return n, err
}

type finalProcessor struct {
	renderInternal *RenderInternal
	extraHeadHTML  template.HTML

	output io.Writer
	buf    bytes.Buffer
	limit  LimitWriter
}

func (p *finalProcessor) Write(data []byte) (int, error) {
	p.limit.Writer = &p.buf
	return p.limit.Write(data)
}

func (p *finalProcessor) Close() error {
	if p.limit.exceeded {
		return ErrRenderedContentTooLarge
	}
	buf := p.buf.Bytes() // no streaming by design, detecting HTML needs the whole content
	buf = bytes.ReplaceAll(buf, []byte(` data-attr-class="`+p.renderInternal.secureIDPrefix), []byte(` class="`))

	if p.extraHeadHTML != "" {
		trimmed := bytes.TrimSpace(buf)
		if len(trimmed) != 0 && trimmed[0] == '<' && trimmed[len(trimmed)-1] == '>' && bytes.Index(trimmed, []byte(`</`)) > 0 {
			if int64(len(p.extraHeadHTML)) > MaxRenderedContentSize()-int64(len(buf)) {
				return ErrRenderedContentTooLarge
			}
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
