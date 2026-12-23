// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package jsonlimit

import (
	"errors"
	"io"
	"net/http"

	"gitea.dev/modules/json"
	"gitea.dev/modules/util"
)

// DecodeWithLimit decodes JSON from reader into v with a size limit.
// Oversized input returns an error wrapping util.ErrInvalidArgument.
func DecodeWithLimit(reader io.Reader, limit int64, v any) error {
	lr := &io.LimitedReader{R: reader, N: limit + 1}
	err := json.NewDecoder(lr).Decode(v)
	if lr.N <= 0 {
		return util.NewInvalidArgumentErrorf("json: input exceeds the size limit: %d bytes", limit)
	}
	return err
}

type limitedReader struct {
	io.ReadCloser
	remainingBytes    int64
	remainingElements int
	inString, escaped bool
	containers        []byte // the open '[' and '{'
}

// NewReader limits the size of JSON input and its total number of array elements, short ones like "{}" take much more memory than input.
// Input above a limit returns an error wrapping util.ErrInvalidArgument.
func NewReader(r io.ReadCloser, maxSize int64, maxElements int) io.ReadCloser {
	return &limitedReader{ReadCloser: r, remainingBytes: maxSize, remainingElements: maxElements}
}

func (l *limitedReader) Read(p []byte) (int, error) {
	n, err := l.ReadCloser.Read(p)
	l.remainingBytes -= int64(n)
	for _, c := range p[:n] {
		switch {
		case l.escaped:
			l.escaped = false
		case l.inString:
			l.escaped, l.inString = c == '\\', c != '"'
		case c == '"':
			l.inString = true
		case c == '[' || c == '{':
			l.containers = append(l.containers, c)
			if c == '[' {
				l.remainingElements--
			}
		case (c == ']' || c == '}') && len(l.containers) > 0:
			l.containers = l.containers[:len(l.containers)-1]
		case c == ',' && len(l.containers) > 0 && l.containers[len(l.containers)-1] == '[':
			l.remainingElements--
		}
	}
	if l.remainingBytes < 0 || l.remainingElements < 0 {
		return 0, util.NewInvalidArgumentErrorf("json: input is too large or has too many array elements")
	}
	return n, err
}

func DecodeFromRequest(w http.ResponseWriter, r *http.Request, limit int64, v any) error {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(v)
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return util.NewInvalidArgumentErrorf("json: request exceeds the size limit: %d bytes", limit)
	}
	return err
}
