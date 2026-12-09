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
