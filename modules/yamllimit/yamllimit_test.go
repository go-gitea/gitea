// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package yamllimit

import (
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"golang.org/x/text/encoding/unicode"
)

func TestUnmarshal(t *testing.T) {
	value := strings.Repeat("a", 1000)
	var result map[string]any
	assert.NoError(t, Unmarshal([]byte("a: &a [x]\nb: *a\n"), 3000, &result))
	assert.NoError(t, Unmarshal([]byte("# %TAG in a comment"), 0, &result))
	assert.Equal(t, map[string]any{"a": []any{"x"}, "b": []any{"x"}}, result)
	assert.ErrorIs(t, Unmarshal([]byte("a: &a [x]\nb: *a\n"), 0, &result), util.ErrInvalidArgument)
	assert.ErrorIs(t, Unmarshal([]byte("a: &a ["+value+"]\nb: &b [*a, *a]\nc: [*b, *b]\n"), 3000, &result), util.ErrInvalidArgument)
	assert.NotErrorIs(t, Unmarshal([]byte(strings.Repeat("a: 1\n", 11)), 0, &result), util.ErrInvalidArgument)
	assert.ErrorIs(t, Unmarshal([]byte(strings.Repeat("a: 1\n", 12)), 0, &result), util.ErrInvalidArgument)

	tagged, _ := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String("%TAG !e! tag:" + value + "\n---\nl: [!e!x a, !e!x b]\n")
	assert.ErrorIs(t, Unmarshal([]byte(tagged), 3000, &result), util.ErrInvalidArgument)

	err := Decode(io.MultiReader(strings.NewReader("a: 1\n---\nb: 2\n"), iotest.ErrReader(io.ErrUnexpectedEOF)), 0, &result)
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF)
}
