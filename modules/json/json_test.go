// Copyright 2025 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package json

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIndent(t *testing.T) {
	buf := &bytes.Buffer{}
	err := Indent(buf, []byte(`{"a":1}`), ">", "  ")
	assert.NoError(t, err)
	assert.Equal(t, `{
>  "a": 1
>}`, buf.String())
}

func TestNewLimitedDecoder(t *testing.T) {
	var v struct{ A, B []int }
	const s = `{"A":[1,2],"B":[3]}`
	assert.NoError(t, NewLimitedDecoder(strings.NewReader(s), false, 6).Decode(&v))
	assert.ErrorIs(t, NewLimitedDecoder(strings.NewReader(s), false, 5).Decode(&v), ErrTooManyElements)
}
