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
	long := strings.Repeat("a", 1000)

	var v map[string]any
	assert.NoError(t, Unmarshal([]byte("s: &s "+long+"\nl: [*s, *s]\n"), 3000, &v))
	assert.Equal(t, []any{long, long}, v["l"])

	assert.ErrorIs(t, Unmarshal([]byte("a: &a ["+long+"]\nb: &b [*a, *a]\nc: [*b, *b]\n"), 3000, &v), util.ErrInvalidArgument)

	tagged, _ := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String("%TAG !e! tag:" + long + "\n---\nl: [!e!x a, !e!x b]\n")
	assert.ErrorIs(t, Unmarshal([]byte(tagged), 3000, &v), util.ErrInvalidArgument)

	assert.NoError(t, Unmarshal([]byte("s: 100%TAGS\n"), 3000, &v))
}
