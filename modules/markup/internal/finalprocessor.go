// Copyright 2024 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package internal

import (
	"bytes"
	"html/template"
	"io"

	"gitea.dev/modules/setting"
	"gitea.dev/modules/util"
)

// ErrRenderedContentTooLarge is a 422 and not a 413, it is the response that is too large and not the request
var ErrRenderedContentTooLarge = util.ErrorWrapTranslatable(util.ErrorWrap(util.ErrUnprocessableContent, "rendered content too large"), "repo.file_too_large")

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
}

func (p *finalProcessor) Write(data []byte) (int, error) {
	if int64(p.buf.Len()+len(data)) > MaxRenderedContentSize() {
		return 0, ErrRenderedContentTooLarge
	}
	return p.buf.Write(data)
}

func (p *finalProcessor) Close() error {
	buf := p.buf.Bytes() // no streaming by design, detecting HTML needs the whole content
	buf = bytes.ReplaceAll(buf, []byte(` data-attr-class="`+p.renderInternal.secureIDPrefix), []byte(` class="`))

	tmp := bytes.TrimSpace(buf)
	isLikelyHTML := len(tmp) != 0 && tmp[0] == '<' && tmp[len(tmp)-1] == '>' && bytes.Index(tmp, []byte(`</`)) > 0
	if !isLikelyHTML {
		// not HTML, write back directly
		_, err := p.output.Write(buf)
		return err
	}

	// add our extra head HTML into output
	headBytes := []byte("<head>")
	posHead := bytes.Index(buf, headBytes)
	var part1, part2 []byte
	if posHead >= 0 {
		part1, part2 = buf[:posHead+len(headBytes)], buf[posHead+len(headBytes):]
	} else {
		part1, part2 = nil, buf
	}
	if len(part1) > 0 {
		if _, err := p.output.Write(part1); err != nil {
			return err
		}
	}
	if _, err := io.WriteString(p.output, string(p.extraHeadHTML)); err != nil {
		return err
	}
	_, err := p.output.Write(part2)
	return err
}
