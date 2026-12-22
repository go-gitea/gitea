// Copyright 2022 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package htmlutil

import (
	"errors"
	"fmt"
	"html/template"
	"io"
	"strings"
)

// ParseSizeAndClass get size and class from string with default values
// If present, "others" expects the new size first and then the classes to use
func ParseSizeAndClass(defaultSize int, defaultClass string, others ...any) (int, string) {
	size := defaultSize
	if len(others) >= 1 {
		if v, ok := others[0].(int); ok && v != 0 {
			size = v
		}
	}
	class := defaultClass
	if len(others) >= 2 {
		if v, ok := others[1].(string); ok && v != "" {
			if class != "" {
				class += " "
			}
			class += v
		}
	}
	return size, class
}

// EscapeArg escapes the value for HTML, basic types and template.HTML are returned as-is
func EscapeArg(v any) any {
	switch v := v.(type) {
	case nil, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, template.HTML:
		return v
	case string:
		return template.HTMLEscapeString(v)
	case template.URL:
		return template.HTMLEscapeString(string(v))
	case fmt.Stringer:
		return template.HTMLEscapeString(v.String())
	default:
		return template.HTMLEscapeString(fmt.Sprint(v))
	}
}

func htmlFormatArgs(s template.HTML, rawArgs []any) []any {
	if !strings.Contains(string(s), "%") || len(rawArgs) == 0 {
		panic("HTMLFormat requires one or more arguments")
	}
	args := make([]any, len(rawArgs))
	for i, v := range rawArgs {
		args[i] = EscapeArg(v)
	}
	return args
}

func HTMLFormat(s template.HTML, rawArgs ...any) template.HTML {
	return template.HTML(fmt.Sprintf(string(s), htmlFormatArgs(s, rawArgs)...))
}

// HTMLWrapper is the markup around a text which is provided later, for example by a translation
type HTMLWrapper struct {
	Start, End template.HTML
}

// HTMLWrap returns the wrapper with the given markup
func HTMLWrap(start, end template.HTML) HTMLWrapper {
	return HTMLWrapper{start, end}
}

// LinkTo returns the wrapper to link a text to the URL
func LinkTo(url string) HTMLWrapper {
	return HTMLWrapper{HTMLFormat(`<a href="%s">`, url), "</a>"}
}

// ExternalLinkTo returns the wrapper to link a text to the URL, opening in a new tab
func ExternalLinkTo(url string) HTMLWrapper {
	return HTMLWrapper{HTMLFormat(`<a target="_blank" rel="noopener noreferrer" href="%s">`, url), "</a>"}
}

func HTMLPrintf(w io.Writer, s template.HTML, rawArgs ...any) (int, error) {
	return fmt.Fprintf(w, string(s), htmlFormatArgs(s, rawArgs)...)
}

func HTMLPrint(w io.Writer, s template.HTML) (int, error) {
	return io.WriteString(w, string(s))
}

func HTMLPrintTag(w io.Writer, tag template.HTML, attrs map[string]string) (written int, err error) {
	n, err := io.WriteString(w, "<"+string(tag))
	written += n
	if err != nil {
		return written, err
	}
	for k, v := range attrs {
		n, err = fmt.Fprintf(w, ` %s="%s"`, template.HTMLEscapeString(k), template.HTMLEscapeString(v))
		written += n
		if err != nil {
			return written, err
		}
	}
	n, err = io.WriteString(w, ">")
	written += n
	return written, err
}

func EscapeString(s string) template.HTML {
	return template.HTML(template.HTMLEscapeString(s))
}

type HTMLWriter interface {
	Err() error
	OriginWriter() io.Writer
	WriteString(s string) HTMLWriter
	WriteHTML(s template.HTML) HTMLWriter
	WriteFormatf(fmt template.HTML, args ...any) HTMLWriter
}

var (
	_ HTMLWriter = (*htmlWriter)(nil)
	_ HTMLWriter = (*HTMLBuilder)(nil)
)

type htmlWriter struct {
	w    io.Writer
	errs []error
}

func (h *htmlWriter) Err() error {
	return errors.Join(h.errs...)
}

func (h *htmlWriter) OriginWriter() io.Writer {
	return h.w
}

func (h *htmlWriter) WriteString(s string) HTMLWriter {
	if _, err := io.WriteString(h.w, template.HTMLEscapeString(s)); err != nil {
		h.errs = append(h.errs, err)
	}
	return h
}

func (h *htmlWriter) WriteHTML(s template.HTML) HTMLWriter {
	if _, err := io.WriteString(h.w, string(s)); err != nil {
		h.errs = append(h.errs, err)
	}
	return h
}

func (h *htmlWriter) WriteFormatf(fmt template.HTML, args ...any) HTMLWriter {
	if _, err := HTMLPrintf(h.w, fmt, args...); err != nil {
		h.errs = append(h.errs, err)
	}
	return h
}

func NewHTMLWriter(w io.Writer) HTMLWriter {
	return &htmlWriter{w: w}
}

type HTMLBuilder struct {
	sb strings.Builder
}

func (b *HTMLBuilder) Err() error {
	return nil
}

func (b *HTMLBuilder) OriginWriter() io.Writer {
	return &b.sb
}

func (b *HTMLBuilder) WriteString(s string) HTMLWriter {
	b.sb.WriteString(template.HTMLEscapeString(s))
	return b
}

func (b *HTMLBuilder) WriteHTML(s template.HTML) HTMLWriter {
	b.sb.WriteString(string(s))
	return b
}

func (b *HTMLBuilder) WriteFormatf(fmt template.HTML, args ...any) HTMLWriter {
	_, _ = HTMLPrintf(&b.sb, fmt, args...)
	return b
}

func (b *HTMLBuilder) HTMLString() template.HTML {
	return template.HTML(b.sb.String())
}

func (b *HTMLBuilder) String() string {
	return b.sb.String()
}
