// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package jsonlimit

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
)

func TestNewReader(t *testing.T) {
	const input = `[{"a":[1,2],"b":"\\\",[,","c":"\\\\"},[]]`
	read := func(maxSize int64, maxElements int) error {
		_, err := io.ReadAll(NewReader(io.NopCloser(iotest.OneByteReader(strings.NewReader(input))), maxSize, maxElements))
		return err
	}
	assert.NoError(t, read(int64(len(input)), 8))
	assert.ErrorIs(t, read(int64(len(input)), 7), util.ErrInvalidArgument)
	assert.ErrorIs(t, read(int64(len(input))-1, 8), util.ErrInvalidArgument)

	// Object members and the containers themselves count too, not only array elements.
	const object = `{"a":0,"b":0,"c":0,"d":0,"e":0,"f":0,"g":0,"h":0,"i":0,"j":0}`
	readObject := func(maxElements int) error {
		_, err := io.ReadAll(NewReader(io.NopCloser(iotest.OneByteReader(strings.NewReader(object))), int64(len(object)), maxElements))
		return err
	}
	assert.NoError(t, readObject(10)) // one '{' plus nine member-separating ','
	assert.ErrorIs(t, readObject(9), util.ErrInvalidArgument)
}

func TestDecode(t *testing.T) {
	for name, decode := range map[string]func(io.Reader, int64, any) error{
		"reader": DecodeWithLimit,
		"request": func(r io.Reader, limit int64, v any) error {
			return DecodeFromRequest(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", r), limit, v)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var v map[string]string
			assert.NoError(t, decode(strings.NewReader(`{"a":"b"}`), 9, &v))
			assert.Equal(t, map[string]string{"a": "b"}, v)

			err := decode(strings.NewReader(`{"a":"bc"}`), 9, &v)
			assert.ErrorIs(t, err, util.ErrInvalidArgument)

			err = decode(strings.NewReader(`{"a":`), 9, &v)
			assert.Error(t, err)
			assert.NotErrorIs(t, err, util.ErrInvalidArgument)
		})
	}
}
