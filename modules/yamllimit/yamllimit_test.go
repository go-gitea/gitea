// Copyright 2026 The Gitea Authors. All rights reserved.
// SPDX-License-Identifier: MIT

package yamllimit

import (
	"strings"
	"testing"

	"gitea.dev/modules/util"

	"github.com/stretchr/testify/assert"
	"golang.org/x/text/encoding/unicode"
)

func TestUnmarshal(t *testing.T) {
	value := strings.Repeat("a", 1000)
	var result map[string]any
	assert.NoError(t, Unmarshal([]byte("a: &a [x]\nb: *a\n"), 3000, &result))
	assert.Equal(t, map[string]any{"a": []any{"x"}, "b": []any{"x"}}, result)
	assert.ErrorIs(t, Unmarshal([]byte("a: &a [x]\nb: *a\n"), 0, &result), util.ErrInvalidArgument)
	// nested aliases count in full: b adds about 2000, c about 4000
	assert.ErrorIs(t, Unmarshal([]byte("a: &a ["+value+"]\nb: &b [*a, *a]\nc: [*b, *b]\n"), 3000, &result), util.ErrInvalidArgument)

	// a text search for the directive would miss it in UTF-16
	tagged, _ := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String("%TAG !e! tag:" + value + "\n---\nl: [!e!x a, !e!x b]\n")
	assert.ErrorIs(t, Unmarshal([]byte(tagged), 3000, &result), util.ErrInvalidArgument)
}
