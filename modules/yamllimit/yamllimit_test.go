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
	assert.ErrorIs(t, Unmarshal([]byte("a: &a ["+value+"]\nb: &b [*a, *a]\nc: [*b, *b]\n"), 3000, &result), util.ErrInvalidArgument)

	tagged, _ := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String("%TAG !e! tag:" + value + "\n---\nl: [!e!x a, !e!x b]\n")
	assert.ErrorIs(t, Unmarshal([]byte(tagged), 3000, &result), util.ErrInvalidArgument)
}
